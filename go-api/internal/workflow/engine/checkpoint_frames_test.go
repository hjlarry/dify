package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestCheckpointParallelFrames(t *testing.T) {
	p := plan(t, `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"each","data":{"type":"iteration","start_node_id":"begin","is_parallel":true,"parallel_nums":3,"iterator_selector":["s","items"],"output_selector":["job","result"]}},
 {"id":"begin","data":{"type":"iteration-start","iteration_id":"each"}},
 {"id":"job","data":{"type":"human-input","iteration_id":"each"}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"values","value_selector":["each","output"]}]}}
 ],"edges":[{"source":"s","target":"each"},{"source":"begin","target":"job"},{"source":"each","target":"end"}]}`)
	pool := engine.NewPool(p.Namespaces()...)
	put(t, pool, engine.Selector{"s", "items"}, []int{10, 20, 30, 40})
	var effects [4]atomic.Int32
	form := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		item, _ := in.Variables.Get(engine.Selector{"each", "item"})
		i := item.Raw().(int64)/10 - 1
		path := in.Path()
		if len(path) != 1 || path[0].Node.ID != "each" || path[0].InvocationID == "" || path[0].Index != int(i) {
			return engine.Result{}, errors.New("lost iteration lineage")
		}
		path[0].Index = -1
		if in.Path()[0].Index != int(i) {
			return engine.Result{}, errors.New("mutable lineage")
		}
		if i != 0 && in.SessionID == "" {
			return engine.Result{Await: engine.Pause{SessionID: fmt.Sprint("session-", i)}}, nil
		}
		effects[i].Add(1)
		return engine.Result{Handle: "go", Outputs: engine.Fields{"result": item}, Usage: engine.Usage{Total: 3}}, nil
	}
	reg := engine.Registry{key("start"): nodes.Start, key("iteration"): nodes.Iteration, key("human-input"): form, key("end"): nodes.End}
	out, err := (engine.Engine{Registry: reg, Parallelism: 3}).Run(t.Context(), p, pool, nil)
	if err != nil || out.Status != engine.Paused {
		t.Fatal(err, out.Status)
	}
	delete(reg, key("iteration"))
	count := 0
	for out.Status == engine.Paused {
		count++
		if count > 4 {
			t.Fatal("no progress")
		}
		out, err = (engine.Engine{Registry: reg, Parallelism: 1}).Resume(t.Context(), p, out.Checkpoint, nil)
		if err != nil {
			t.Fatal(err, count)
		}
	}
	b, _ := json.Marshal(out.Outputs)
	if string(b) != `{"values":[10,20,30,40]}` || out.Usage.Total != 12 || out.Steps != 3 || out.TotalSteps != 10 {
		t.Fatal(string(b), out)
	}
	for i := range effects {
		if effects[i].Load() != 1 {
			t.Fatal(i, effects[i].Load())
		}
	}
}

func TestCheckpointNestedLoop(t *testing.T) {
	root := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"tool","data":{"type":"tool"}},{"id":"e","data":{"type":"end","outputs":[{"variable":"rounds","value_selector":["tool","rounds"]},{"variable":"value","value_selector":["tool","value"]}]}}],"edges":[{"source":"s","target":"tool"},{"source":"tool","target":"e"}]}`)
	graph := `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"repeat","data":{"type":"loop","loop_count":9,"start_node_id":"begin","loop_variables":[{"label":"i","value":"0","value_type":"constant","var_type":"number"}],"logical_operator":"and","break_conditions":[{"variable_selector":["repeat","i"],"varType":"number","comparison_operator":"≥","value":"2"}]}},
 {"id":"begin","data":{"type":"loop-start","loop_id":"repeat"}},
 {"id":"write","data":{"type":"code","loop_id":"repeat"}},
 {"id":"ask","data":{"type":"human-input","loop_id":"repeat"}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"rounds","value_selector":["repeat","loop_round"]},{"variable":"value","value_selector":["repeat","i"]}]}}
 ],"edges":[{"source":"s","target":"repeat"},{"source":"begin","target":"write"},{"source":"write","target":"ask"},{"source":"repeat","target":"e"}]}`
	var writes, load, auth int
	reg := engine.Registry{key("start"): nodes.Start, key("loop"): nodes.Loop, key("end"): nodes.End}
	reg[key("code")] = func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		path := engine.Selector{"repeat", "i"}
		w, _ := in.Variables.Variable(path)
		if w.Value.Raw() != int64(writes) {
			return engine.Result{}, errors.New("lost loop progress")
		}
		writes++
		w.Value, _ = engine.NewValue(writes)
		return engine.Result{Writes: []engine.Write{w}, Usage: engine.Usage{Total: 4}}, nil
	}
	reg[key("human-input")] = func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		if in.SessionID == "" {
			return engine.Result{Await: engine.Pause{SessionID: in.ID}}, nil
		}
		p := in.Path()
		if len(p) != 2 || p[0].Node.Type != "tool" || p[1].Node.Type != "loop" || p[0].InvocationID == "" || p[0].InvocationID == p[1].InvocationID {
			return engine.Result{}, errors.New("lost nested path")
		}
		if in.Depth != 1 || in.ID != in.SessionID {
			return engine.Result{}, errors.New("lost nested identity")
		}
		return engine.Result{Handle: "done"}, nil
	}
	src := nodes.WorkflowSource{ID: "published-1", Registry: reg, Plan: plan(t, graph), Pool: engine.NewPool()}
	reg[key("tool")] = nodes.WorkflowTool(1, func(context.Context, engine.Invocation) (nodes.WorkflowSource, error) { load++; return src, nil })
	out, err := (engine.Engine{Registry: reg, Parallelism: 1}).Run(t.Context(), root, nil, nil)
	if err != nil || out.Status != engine.Paused {
		t.Fatal(err, out.Status)
	}
	delete(reg, key("loop"))
	delete(reg, key("tool"))
	e := engine.Engine{Registry: reg, ResumeLoop: nodes.ResumeLoop, ResumeWorkflow: func(_ context.Context, in engine.Invocation, id string) (engine.Subworkflow, error) {
		if id != "published-1" || in.Node.ID != "tool" {
			return engine.Subworkflow{}, errors.New("wrong source")
		}
		auth++
		return nodes.WorkflowRequest(1, in, src), nil
	}}
	src.Plan = plan(t, strings.Replace(graph, "loop_count\":9", "loop_count\":3", 1))
	if _, err = e.Resume(t.Context(), root, out.Checkpoint, nil); !errors.Is(err, engine.ErrCheckpoint) {
		t.Fatal("changed version accepted", err)
	}
	for i := 1; i <= 2; i++ {
		src.Plan = plan(t, graph)
		if out.Status != engine.Paused || writes != i {
			t.Fatal(i, writes, out.Status)
		}
		out, err = e.Resume(t.Context(), root, out.Checkpoint, nil)
		if err != nil {
			t.Fatal(i, err)
		}
	}
	if out.Status != engine.Succeeded || out.Outputs["rounds"] != int64(2) || out.Outputs["value"] != int64(2) || writes != 2 || load != 1 || auth != 3 || out.Usage.Total != 8 {
		t.Fatal(out, writes, load, auth)
	}
}
