package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestExecutionProgressRestoresReplyAndUsage(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"call","data":{"type":"tool"}},{"id":"reply","data":{"type":"answer","answer":"prefix {{#call.text#}}"}}],"edges":[{"id":"1","source":"s","target":"call"},{"id":"2","source":"call","target":"reply"}]}`)
	var calls atomic.Int32
	var snapshots [][]byte
	var text strings.Builder
	cut := errors.New("delivery lost")
	e := engine.Engine{RunID: "durable", Parallelism: 1, Registry: engine.Registry{
		key("start"): passthrough,
		key("tool"): func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
			calls.Add(1)
			return engine.Result{Outputs: engine.Fields{"text": "你好"}, Usage: engine.Usage{Prompt: 4, Completion: 3}}, nil
		},
		key("answer"): nodes.Answer,
	}, Visible: func(ctx context.Context, ev engine.Event) error { text.WriteString(ev.Chunk.Text); return nil },
		Progress: func(ctx context.Context, b []byte) error {
			snapshots = append(snapshots, b)
			if len(snapshots) == 2 {
				return cut
			}
			return nil
		}}
	ctx := t.Context()
	if _, err := e.Run(ctx, p, nil, nil); !errors.Is(err, cut) || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
	if _, err := e.Resume(ctx, p, snapshots[1], nil); !errors.Is(err, engine.ErrCheckpoint) {
		t.Fatal("accepted progress as a pause", err)
	}
	bad := e
	bad.RunID = "foreign"
	if _, err := bad.Recover(ctx, p, snapshots[1], nil); !errors.Is(err, engine.ErrCheckpoint) {
		t.Fatal("foreign run", err)
	}
	result, err := e.Recover(ctx, p, snapshots[1], nil)
	if err != nil || result.Status != engine.Succeeded || result.Steps != 3 || result.Usage.Total != 7 || text.String() != "prefix 你好" || calls.Load() != 1 || len(snapshots) != 3 {
		t.Fatal(result, err, text.String(), calls.Load(), len(snapshots))
	}
	result, err = e.Recover(ctx, p, snapshots[2], nil)
	if err != nil || result.Status != engine.Succeeded || result.Steps != 3 || result.Usage.Total != 7 || text.String() != "prefix 你好" || calls.Load() != 1 {
		t.Fatal(result, err, text.String())
	}
}

func TestProgressFencesNewAttempts(t *testing.T) {
	var launches atomic.Int32
	p := parallelPlan(t, 5)
	e := engine.Engine{Registry: engine.Registry{key("start"): passthrough, key("code"): func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
		launches.Add(1)
		return engine.Result{}, nil
	}}, Progress: func(context.Context, []byte) error { return engine.ErrCheckpoint }}
	if _, err := e.Run(t.Context(), p, nil, nil); !errors.Is(err, engine.ErrCheckpoint) || launches.Load() != 0 {
		t.Fatal(err, launches.Load())
	}
}

// Lose the process at every safe boundary, including inside a parent with
// multiple runnable child frames. Each item must still be evaluated once.
func TestRecoverBetweenIterationSlots(t *testing.T) {
	p := iterationPlan(t, "terminated", 2, false)
	pool := engine.NewPool(p.Namespaces()...)
	put(t, pool, engine.Selector{"s", "items"}, []int{1, 2, 3, 4})
	var calls [5]int
	e := iterationEngine(func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		v, _ := in.Variables.Get(engine.Selector{"each", "item"})
		i := v.Raw().(int64)
		calls[i]++
		return engine.Result{Outputs: engine.Fields{"result": i}, Usage: engine.Usage{Prompt: 2, Completion: 1}}, nil
	}, 1)
	e.Visible = func(context.Context, engine.Event) error { return nil }
	var data []byte
	cut := errors.New("worker exit")
	e.Progress = func(_ context.Context, b []byte) error { data = b; return cut }
	out, err := e.Run(t.Context(), p, pool, nil)
	n := 0
	for errors.Is(err, cut) && n < 10 {
		n++
		out, err = e.Recover(t.Context(), p, data, nil)
	}
	b, _ := json.Marshal(out.Outputs)
	if err != nil || out.Status != engine.Succeeded || n != 7 || string(b) != `{"values":[1,2,3,4]}` || out.Usage.Total != 12 || out.TotalSteps != 7 || calls != [5]int{0, 1, 1, 1, 1} {
		t.Fatal(n, string(b), out, err, calls)
	}
}

func TestRetryAfterWorkerRestart(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"job","data":{"type":"code","retry_config":{"retry_enabled":true,"max_retries":1,"retry_interval":0}}},{"id":"done","data":{"type":"end"}}],"edges":[{"source":"s","target":"job"},{"source":"job","target":"done"}]}`)
	var attempts int
	var id string
	var data []byte
	cut := errors.New("restart on scheduled retry")
	e := engine.Engine{Registry: engine.Registry{key("start"): passthrough, key("end"): nodes.End, key("code"): func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		attempts++
		if in.Attempt == 1 {
			id = in.ID
			return engine.Result{Usage: engine.Usage{Total: 5}}, errors.New("busy")
		}
		if in.ID != id || in.Attempt != 2 {
			return engine.Result{}, errors.New("retry identity changed")
		}
		return engine.Result{Usage: engine.Usage{Total: 2}}, nil
	}}}
	e.Progress = func(_ context.Context, b []byte) error {
		if attempts == 1 {
			data = b
			return cut
		}
		return nil
	}
	if _, err := e.Run(t.Context(), p, nil, nil); !errors.Is(err, cut) {
		t.Fatal(err)
	}
	out, err := e.Recover(t.Context(), p, data, nil)
	if err != nil || attempts != 2 || out.Steps != 4 || out.Usage.Total != 7 {
		t.Fatal(out, err, attempts)
	}
}

func TestRecoverFileLinks(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"call","data":{"type":"tool"}}],"edges":[{"id":"1","source":"s","target":"call"}]}`)
	file := engine.File{Reference: "file-1", TransferMethod: "local_file", Type: "image", URL: "https://example.invalid/expired"}
	vars := engine.NewPool()
	if err := vars.Set(engine.Selector{"s", "nested"}, engine.Fields{"files": []engine.File{file}}); err != nil {
		t.Fatal(err)
	}
	var snapshot []byte
	cut := errors.New("crash")
	calls := 0
	run := engine.Engine{RunID: "test", Registry: engine.Registry{key("start"): nodes.Start, key("tool"): func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		calls++
		v, ok := in.Variables.Get(engine.Selector{"s", "nested"})
		if !ok || v.Raw().(engine.Fields)["files"].([]any)[0].(engine.File).URL != "new" {
			return engine.Result{}, errors.New("stale link")
		}
		return engine.Result{}, nil
	}}, Progress: func(ctx context.Context, b []byte) error { snapshot = b; return cut }}
	if _, err := run.Run(t.Context(), p, vars, nil); !errors.Is(err, cut) || strings.Contains(string(snapshot), "expired") {
		t.Fatal(err)
	}
	run.Progress = nil
	run.FileURL = func(context.Context, engine.File) (string, error) { return "", errors.New("revoked") }
	if _, err := run.Recover(t.Context(), p, snapshot, nil); !errors.Is(err, engine.ErrCheckpoint) || calls != 0 {
		t.Fatal(err, calls)
	}
	run.FileURL = func(_ context.Context, f engine.File) (string, error) {
		if f.Reference != "file-1" || f.URL != "" {
			return "", errors.New("invalid reference")
		}
		return "new", nil
	}
	if out, err := run.Recover(t.Context(), p, snapshot, nil); err != nil || out.Status != engine.Succeeded || calls != 1 {
		t.Fatal(out, err, calls)
	}
}
