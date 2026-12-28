package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

const approvals = `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"tool","data":{"type":"tool"}},
 {"id":"a","data":{"type":"human-input","title":"review"}},
 {"id":"b","data":{"type":"human-input","title":"audit"}},
 {"id":"done","data":{"type":"end","outputs":[{"variable":"left","value_selector":["a","action"]},{"variable":"right","value_selector":["b","action"]},{"variable":"data","value_selector":["tool","data"]}]}}
],"edges":[
 {"id":"s1","source":"s","target":"tool"},
 {"id":"s2","source":"tool","target":"a"},{"id":"s3","source":"tool","target":"b"},
 {"id":"s4","source":"a","sourceHandle":"accepted","target":"done"},
 {"id":"s5","source":"b","sourceHandle":"accepted","target":"done"}
]}`

func TestParallelPauseJoin(t *testing.T) {
	for _, width := range []int{1, 2, 8} {
		var calls, join atomic.Int32
		var mu sync.Mutex
		ids := map[string]string{}
		var last int64
		var previous string
		var data []byte
		for phase := 0; phase < 3; phase++ {
			reg := engine.Registry{
				key("start"): passthrough,
				key("tool"): func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
					calls.Add(1)
					return engine.Result{Outputs: engine.Fields{"data": int64(9007199254740993)}, Usage: engine.Usage{Prompt: 6, Completion: 7}}, nil
				},
				key("human-input"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
					mu.Lock()
					defer mu.Unlock()
					name := in.Node.ID
					if id, seen := ids[name]; seen {
						if in.ID != id || in.SessionID != "session-"+name {
							return engine.Result{}, errors.New("lost form identity")
						}
					} else {
						if phase != 0 || in.SessionID != "" {
							return engine.Result{}, errors.New("missing approval")
						}
						ids[name] = in.ID
					}
					if phase == 0 || name == "b" && phase == 1 {
						return engine.Result{Await: engine.Pause{SessionID: "session-" + name}}, nil
					}
					return engine.Result{Handle: "accepted", Outputs: engine.Fields{"action": name + "!"}}, nil
				},
				key("end"): func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
					join.Add(1)
					return nodes.End(ctx, in, emit)
				},
			}
			p := plan(t, approvals)
			e := engine.Engine{Registry: reg, Parallelism: width}
			var ended bool
			sink := func(_ context.Context, ev engine.Event) error {
				if ended || ev.Sequence != last+1 || ev.Outcome.Checkpoint != nil || previous != "" && ev.RunID != previous {
					return errors.New("wrong event sequence")
				}
				last, previous, ended = ev.Sequence, ev.RunID, ev.Terminal()
				if phase != 0 && ev.Kind == engine.GraphRunStarted && ev.Reason != "resumption" {
					return errors.New("missing resumption")
				}
				if ev.Kind == engine.FrameFinished && phase < 2 {
					return errors.New("closed a suspended frame")
				}
				return nil
			}
			var out engine.Outcome
			var err error
			if phase == 0 {
				out, err = e.Run(t.Context(), p, nil, sink)
			} else {
				out, err = e.Resume(t.Context(), p, slices.Clone(data), sink)
			}
			if err != nil || !ended || out.Steps != 4+2*phase || out.TotalSteps != out.Steps || out.Usage.Total != 13 || calls.Load() != 1 {
				t.Fatal(width, phase, err, out.Status, out.Steps, out.Usage, calls.Load())
			}
			if phase < 2 {
				if out.Status != engine.Paused || len(out.Checkpoint) == 0 || len(out.Reasons) != 2-phase || join.Load() != 0 {
					t.Fatal(phase, out.Status, out.Reasons)
				}
				data = out.Checkpoint
				continue
			}
			if out.Status != engine.Succeeded || len(out.Checkpoint) != 0 || join.Load() != 1 || out.Outputs["left"] != "a!" || out.Outputs["right"] != "b!" || out.Outputs["data"] != int64(9007199254740993) {
				t.Fatal(out, join.Load())
			}
		}
	}
}

func TestCheckpointRoundTrip(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		graph := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"call","data":{"type":"code","retry_config":{"retry_enabled":true,"max_retries":1,"retry_interval":30000}}},{"id":"ask","data":{"type":"human-input"}},{"id":"wait","data":{"type":"answer","answer":"approved"}}],"edges":[{"id":"1","source":"s","target":"call"},{"id":"2","source":"s","target":"ask"},{"id":"3","source":"s","target":"wait"}]}`
		var attempts []int
		var firstID string
		code := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			attempts = append(attempts, in.Attempt)
			if in.Attempt == 1 {
				firstID = in.ID
				return engine.Result{Inputs: engine.Fields{"input": "original"}, Usage: engine.Usage{Total: 5}}, &engine.NodeError{Type: "Transient", Message: "offline"}
			}
			if firstID != in.ID {
				return engine.Result{}, errors.New("retry changed identity")
			}
			return engine.Result{Usage: engine.Usage{Total: 3}}, nil
		}
		reg := engine.Registry{key("start"): passthrough, key("code"): code, key("answer"): nodes.Answer, key("human-input"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			if in.SessionID == "" {
				time.Sleep(2 * time.Second)
				return engine.Result{Await: engine.Pause{SessionID: "ask-1"}}, nil
			}
			return engine.Result{Handle: "ok"}, nil
		}}
		p := plan(t, graph)
		pool := engine.NewPool(p.Namespaces()...)
		secret, _ := engine.Typed(engine.Secret, "private-checkpoint")
		if err := pool.Set(engine.Selector{"env", "key"}, secret); err != nil {
			t.Fatal(err)
		}
		paused, err := (engine.Engine{Registry: reg, Parallelism: 1, MaxTime: 35 * time.Second, MaxSteps: 6, RunID: "fixed"}).Run(t.Context(), p, pool, nil)
		if err != nil || paused.Status != engine.Paused || paused.Steps != 3 || paused.Exceptions != 1 || paused.Elapsed != 2*time.Second || !slices.Equal(attempts, []int{1}) {
			t.Fatal(err, paused.Status, paused.Steps, paused.Elapsed)
		}
		if b, err := json.Marshal(paused); err != nil || bytes.Contains(b, []byte("private-checkpoint")) || bytes.Contains(b, []byte("Checkpoint")) {
			t.Fatal("checkpoint escaped into result JSON")
		}
		data := paused.Checkpoint
		e := engine.Engine{Registry: reg}
		corrupted := bytes.Replace(data, []byte("private-checkpoint"), []byte("corrupt-checkpoint"), 1)
		for _, bad := range [][]byte{nil, corrupted, data[:len(data)/2], bytes.Replace(data, []byte("go-graphon/1"), []byte("go-graphon/2"), 1)} {
			if _, err := e.Resume(t.Context(), p, bad, nil); !errors.Is(err, engine.ErrCheckpoint) {
				t.Fatal("accepted corrupt state", err)
			}
		}
		if _, err := e.Resume(t.Context(), plan(t, strings.Replace(graph, "approved", "changed", 1)), data, nil); !errors.Is(err, engine.ErrCheckpoint) {
			t.Fatal("accepted another graph")
		}
		if _, err := (engine.Engine{RunID: "another"}).Resume(t.Context(), p, data, nil); !errors.Is(err, engine.ErrCheckpoint) {
			t.Fatal("accepted another run")
		}
		time.Sleep(48 * time.Hour)
		var retries int
		out, err := e.Resume(t.Context(), plan(t, graph), data, func(_ context.Context, ev engine.Event) error {
			if ev.Kind == engine.NodeRunRetry {
				retries++
				if ev.RetryIndex != 1 || ev.ErrorType != "Transient" || ev.Result.Inputs["input"] != "original" || ev.InvocationID != firstID {
					return errors.New("lost retry")
				}
			}
			return nil
		})
		if err != nil || out.Status != engine.PartialSucceeded || out.Outputs["answer"] != "approved" || out.Elapsed != 30*time.Second || out.Steps != 6 || out.Usage.Total != 8 || out.RunID != "fixed" || retries != 1 || !slices.Equal(attempts, []int{1, 2}) {
			t.Fatal(err, out, retries, attempts)
		}
	})
}
func TestResumedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := plan(t, approvals)
		reg := engine.Registry{key("start"): passthrough, key("tool"): passthrough, key("human-input"): func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			if in.SessionID != "" {
				<-ctx.Done()
				return engine.Result{}, ctx.Err()
			}
			time.Sleep(time.Second)
			return engine.Result{Await: engine.Pause{SessionID: in.ID}}, nil
		}}
		paused, err := (engine.Engine{Registry: reg, Parallelism: 1, MaxTime: 5 * time.Second}).Run(t.Context(), p, nil, nil)
		if err != nil || paused.Elapsed != 2*time.Second {
			t.Fatal(err, paused.Elapsed)
		}
		time.Sleep(24 * time.Hour)
		for _, steps := range []int{3, 0} {
			out, err := (engine.Engine{Registry: reg, MaxSteps: steps, MaxTime: time.Hour}).Resume(t.Context(), p, paused.Checkpoint, nil)
			if err == nil || out.Status != engine.Aborted || steps == 0 && (!errors.Is(err, context.DeadlineExceeded) || out.Elapsed != 5*time.Second) || steps > 0 && out.Steps != 4 {
				t.Fatal(err, out)
			}
		}
	})
}
