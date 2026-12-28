package workflow_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

const nestedIteration = `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"it","data":{"type":"iteration","iterator_selector":["s","numbers"],"output_selector":["outer","i"],"start_node_id":"it0","is_parallel":false}},
 {"id":"it0","parentId":"it","data":{"type":"iteration-start"}},
 {"id":"outer","parentId":"it","data":{"type":"loop","start_node_id":"o0","loop_count":2,"break_conditions":[],"loop_variables":[
 {"label":"seed","var_type":"number","value_type":"variable","value":["it","item"]},
 {"label":"i","var_type":"number","value_type":"variable","value":["outer","seed"]}]}},
 {"id":"o0","parentId":"outer","data":{"type":"loop-start"}},
 {"id":"inner","parentId":"outer","data":{"type":"loop","start_node_id":"i0","loop_count":9,"break_conditions":[],"loop_variables":[]}},
 {"id":"i0","parentId":"inner","data":{"type":"loop-start"}},
 {"id":"add","parentId":"inner","data":{"type":"assigner","version":"2","items":[
 {"variable_selector":["outer","i"],"operation":"+=","input_type":"constant","value":1},
 {"variable_selector":["conversation","num"],"operation":"+=","input_type":"constant","value":1}]}},
 {"id":"break","parentId":"inner","data":{"type":"loop-end"}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"items","value_selector":["it","output"]},{"variable":"count","value_selector":["conversation","num"]}]}}
 ],"edges":[{"source":"s","target":"it"},{"source":"it0","target":"outer"},{"source":"o0","target":"inner"},{"source":"i0","target":"add"},{"source":"add","target":"break"},{"source":"it","target":"e"}]}`

func containerEngine() engine.Engine {
	return engine.Engine{Parallelism: 1, Registry: engine.Registry{
		{Type: "start", Version: "1"}:     nodes.Start,
		{Type: "iteration", Version: "1"}: nodes.Iteration,
		{Type: "loop", Version: "1"}:      nodes.Loop,
		{Type: "loop-end", Version: "1"}:  nodes.LoopEnd,
		{Type: "assigner", Version: "2"}:  nodes.AssignV2,
		{Type: "end", Version: "1"}:       nodes.End,
	}}
}

func TestNestedIterationAndLoop(t *testing.T) {
	p, err := workflow.Compiler().Compile([]byte(nestedIteration), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []int{0, 4} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			pool := engine.NewPool(p.Namespaces()...)
			if err := pool.Set(engine.Selector{"s", "numbers"}, []int{10, 20, 30}); err != nil {
				t.Fatal(err)
			}
			if err := pool.Set(engine.Selector{"conversation", "num"}, 0); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			e := containerEngine()
			e.MaxSteps = limit
			open := map[string]string{}
			closed := map[string]bool{}
			var inner, outer int
			out, err := e.Run(ctx, p, pool, func(_ context.Context, e engine.Event) error {
				switch e.Kind {
				case engine.FrameStarted:
					if _, ok := open[e.ParentFrameID]; e.ParentFrameID != "" && !ok {
						return errors.New("child started without parent")
					}
					if _, ok := open[e.FrameID]; ok || closed[e.FrameID] {
						return errors.New("frame identity reused")
					}
					open[e.FrameID] = e.ParentFrameID
				case engine.FrameFinished:
					if _, ok := open[e.FrameID]; !ok {
						t.Error("unexpected frame close")
					}
					for _, parent := range open {
						if parent == e.FrameID {
							t.Error("parent closed before child")
						}
					}
					delete(open, e.FrameID)
					closed[e.FrameID] = true
				case engine.NodeRunLoopSucceeded:
					if e.NodeID == "inner" {
						if e.Result.Outputs["loop_round"] != 1 || e.Result.Metadata["completed_reason"] != "loop_break" {
							t.Error("local break", e.Result)
						}
						inner++
					} else {
						if e.Result.Outputs["loop_round"] != 2 || e.Result.Metadata["completed_reason"] != "loop_completed" {
							t.Error("outer terminated early", e.Result)
						}
						outer++
					}
				}
				return nil
			})
			if len(open) > 0 || ctx.Err() != nil {
				t.Fatal(open, err)
			}
			if limit != 0 {
				if out.Status != engine.Aborted || !errors.Is(err, context.Canceled) || out.TotalSteps != limit+1 || out.Steps != 2 {
					t.Fatal("budget did not include inner calls", out, err)
				}
				return
			}
			if err != nil || inner != 6 || outer != 3 || out.Steps != 3 || out.TotalSteps != 24 || len(closed) != 16 {
				t.Fatal(out, err, inner, outer, len(closed))
			}
			if !reflect.DeepEqual(out.Outputs["items"], []any{int64(12), int64(22), int64(32)}) || out.Outputs["count"] != int64(6) {
				t.Fatal(out)
			}
			if len(pool.ByPrefix("outer")) != 0 || len(pool.ByPrefix("inner")) != 0 {
				t.Fatal("loop values leaked to root")
			}
		})
	}
}

func TestBreakBeforeFirstLoopFrame(t *testing.T) {
	graph := `{"nodes":[{"id":"s","data":{"type":"start"}},
 {"id":"l","data":{"type":"loop","loop_count":3,"start_node_id":"b","loop_variables":[{"label":"n","var_type":"number","value_type":"constant","value":"5"}],"break_conditions":[{"variable_selector":["l","n"],"comparison_operator":"≥","value":"5"}]}},
 {"id":"b","parentId":"l","data":{"type":"loop-start"}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"value","value_selector":["l","n"]},{"variable":"rounds","value_selector":["l","loop_round"]}]}}],
 "edges":[{"source":"s","target":"l"},{"source":"l","target":"e"}]}`
	for _, prebreak := range []bool{true, false} {
		raw := graph
		if !prebreak {
			raw = strings.Replace(graph, `"value":"5"`, `"value":"4"`, 1)
		}
		p, err := workflow.Compiler().Compile([]byte(raw), "")
		if err != nil {
			t.Fatal(err)
		}
		rounds := 0
		out, err := containerEngine().Run(t.Context(), p, nil, func(_ context.Context, e engine.Event) error {
			if e.Kind == engine.FrameStarted && e.FrameID != "root" {
				rounds++
			}
			return nil
		})
		if err != nil || prebreak && (rounds != 0 || out.Outputs["rounds"] != nil || out.Outputs["value"] != int64(5)) || !prebreak && (rounds != 3 || out.Outputs["rounds"] != int64(3)) {
			t.Fatal(out, err, rounds)
		}
	}
}
