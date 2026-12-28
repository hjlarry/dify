package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func iterationPlan(t *testing.T, mode string, width int, flatten bool) *engine.Plan {
	t.Helper()
	return plan(t, fmt.Sprintf(`{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"each","data":{"type":"iteration","start_node_id":"begin","is_parallel":%t,"parallel_nums":%d,"iterator_selector":["s","items"],"output_selector":["job","result"],"flatten_output":%t,"error_handle_mode":"%s"}},
 {"id":"begin","data":{"type":"iteration-start","iteration_id":"each"}},
 {"id":"job","data":{"type":"code","iteration_id":"each"}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"values","value_selector":["each","output"]}]}}
 ],"edges":[{"source":"s","target":"each"},{"source":"begin","target":"job"},{"source":"each","target":"end"}]}`, width > 1, width, flatten, mode))
}

func iterationEngine(fn engine.Executor, limit int) engine.Engine {
	return engine.Engine{Parallelism: limit, Registry: engine.Registry{
		key("start"): nodes.Start, key("iteration"): nodes.Iteration, key("code"): fn, key("end"): nodes.End,
	}}
}

func TestIterationOrderingAndFailureModes(t *testing.T) {
	for _, tc := range []struct {
		mode          string
		flatten, fail bool
		want          string
		status        engine.Status
	}{
		{"terminated", true, false, "[1,10,2,20,3,30]", engine.Succeeded},
		{"terminated", false, false, "[[1,10],[2,20],[3,30]]", engine.Succeeded},
		{"continue-on-error", false, true, "[[1,10],null,[3,30]]", engine.PartialSucceeded},
		{"remove-abnormal-output", false, true, "[[1,10],[3,30]]", engine.PartialSucceeded},
		{"continue-on-error", true, true, "[1,10,3,30]", engine.PartialSucceeded},
		{"terminated", false, true, "[[1,10],[3,30]]", engine.Failed},
	} {
		t.Run(fmt.Sprintf("%s/%t/%t", tc.mode, tc.flatten, tc.fail), func(t *testing.T) {
			p := iterationPlan(t, tc.mode, 3, tc.flatten)
			pool := engine.NewPool(p.Namespaces()...)
			put(t, pool, engine.Selector{"s", "items"}, []int{1, 2, 3})
			release := []chan struct{}{make(chan struct{}), make(chan struct{}), make(chan struct{})}
			var work, active atomic.Int32
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			code := func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
				index, err := in.Variables.Require(engine.Selector{"each", "index"}, engine.Integer)
				if err != nil {
					return engine.Result{}, err
				}
				i := index.Raw().(int64)
				item, _ := in.Variables.Get(engine.Selector{"each", "item"})
				if in.FrameID == "root" || item.Raw() != i+1 {
					t.Error("wrong item", item, i)
				}
				active.Add(1)
				defer active.Add(-1)
				if work.Add(1) == 3 {
					close(release[2])
				}
				select {
				case <-ctx.Done():
					return engine.Result{}, ctx.Err()
				case <-release[i]:
				}
				out := engine.Result{Usage: engine.Usage{Total: 3}}
				if tc.fail && i == 1 {
					return out, errors.New("bad item")
				}
				out.Outputs = engine.Fields{"result": []int64{i + 1, (i + 1) * 10}}
				return out, nil
			}
			open := map[string]int{}
			var order []int
			var result string
			out, err := iterationEngine(code, 3).Run(ctx, p, pool, func(_ context.Context, e engine.Event) error {
				if e.Kind == engine.FrameStarted && e.FrameID != "root" {
					if e.ParentFrameID != "root" || e.ContainerID != "each" || e.RootID != "begin" {
						t.Error(e)
					}
					open[e.FrameID] = e.Index
				}
				if e.Kind == engine.FrameFinished && e.FrameID != "root" {
					idx, ok := open[e.FrameID]
					if !ok {
						t.Fatal("frame closed twice")
					}
					order = append(order, idx)
					delete(open, e.FrameID)
					if idx > 0 {
						close(release[idx-1])
					}
				}
				if e.Kind == engine.NodeRunIterationSucceeded || e.Kind == engine.NodeRunIterationFailed {
					raw, _ := json.Marshal(e.Result.Outputs["output"])
					result = string(raw)
					if e.Result.Usage.Total != 9 {
						t.Error("container usage", e.Result.Usage)
					}
				}
				return nil
			})
			if (err != nil) != (tc.status == engine.Failed) || out.Status != tc.status || out.Usage.Total != 9 || out.TotalSteps != out.Steps+3 || result != tc.want || active.Load() != 0 || len(open) != 0 || !slices.Equal(order, []int{2, 1, 0}) {
				t.Fatal(out, err, order, result)
			}
			if tc.status != engine.Failed {
				raw, _ := json.Marshal(out.Outputs["values"])
				if string(raw) != tc.want {
					t.Error(string(raw))
				}
			}
			if len(pool.ByPrefix("job")) != 0 || pool.ByPrefix("each")["item"] != nil {
				t.Fatal("child state leaked")
			}
		})
	}
}

func TestSingleSlotIterationAndWriteBack(t *testing.T) {
	for _, items := range []any{nil, []int{}, []int{1, 2, 3, 4}} {
		p := iterationPlan(t, "terminated", 10, false)
		pool := engine.NewPool(p.Namespaces()...)
		put(t, pool, engine.Selector{"s", "items"}, items)
		put(t, pool, engine.Selector{"conversation", "count"}, 0)
		var calls int64
		code := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			prev, _ := in.Variables.Get(engine.Selector{"conversation", "count"})
			if prev.Raw() != calls {
				t.Error(prev, calls)
			}
			calls++
			v, _ := engine.NewValue(calls)
			return engine.Result{Writes: []engine.Write{{Selector: engine.Selector{"conversation", "count"}, Value: v}, {Selector: engine.Selector{"s", "items"}, Value: v}, {Selector: engine.Selector{"conversation", "new"}, Value: v}}, Outputs: engine.Fields{"result": calls}}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		out, err := iterationEngine(code, 1).Run(ctx, p, pool, nil)
		cancel()
		if err != nil || out.Status != engine.Succeeded || out.TotalSteps != 3+int(calls) || pool.ByPrefix("conversation")["count"] != calls || pool.ByPrefix("conversation")["new"] != nil {
			t.Fatal(out, err, calls)
		}
		if calls == 0 && len(out.Outputs["values"].([]any)) != 0 {
			t.Error(out)
		}
		if calls != 0 && (!reflect.DeepEqual(out.Outputs["values"], []any{int64(1), int64(2), int64(3), int64(4)}) || !reflect.DeepEqual(pool.ByPrefix("s")["items"], out.Outputs["values"])) {
			t.Fatal(out)
		}
	}
}
