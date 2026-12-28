package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func plan(t *testing.T, graph string) *engine.Plan {
	t.Helper()
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func parallelPlan(t *testing.T, width int) *engine.Plan {
	t.Helper()
	nodes := []engine.Fields{{"id": "start", "data": engine.Fields{"type": "start"}}, {"id": "end", "data": engine.Fields{"type": "end"}}}
	edges := []engine.Fields{}
	for i := range width {
		id := fmt.Sprintf("n%d", i)
		nodes = append(nodes, engine.Fields{"id": id, "data": engine.Fields{"type": "code"}})
		edges = append(edges, engine.Fields{"id": "in" + id, "source": "start", "target": id}, engine.Fields{"id": "out" + id, "source": id, "target": "end"})
	}
	raw, err := json.Marshal(engine.Fields{"nodes": nodes, "edges": edges})
	if err != nil {
		t.Fatal(err)
	}
	return plan(t, string(raw))
}

func key(typ string) engine.Key { return engine.Key{Type: typ, Version: "1"} }

func passthrough(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	return engine.Result{Outputs: in.Variables.ByPrefix(in.Node.ID)}, nil
}

func TestSchedulerReadinessAndJoin(t *testing.T) {
	p := parallelPlan(t, 2)
	left := make(chan struct{})
	var endCalls atomic.Int32
	registry := engine.Registry{
		key("start"): passthrough,
		key("code"): func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			v, err := in.Variables.Require(engine.Selector{"start", "query"}, engine.String)
			if err != nil {
				return engine.Result{}, err
			}
			if in.Node.ID == "n0" {
				select {
				case <-ctx.Done():
					return engine.Result{}, ctx.Err()
				case <-left:
				}
			}
			return engine.Result{Outputs: engine.Fields{"result": in.Node.ID + ":" + v.Text()}}, nil
		},
		key("end"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			endCalls.Add(1)
			output := engine.Fields{}
			for _, id := range []string{"n0", "n1"} {
				v, err := in.Variables.Require(engine.Selector{id, "result"}, engine.String)
				if err != nil {
					return engine.Result{}, err
				}
				output[id] = v.Raw()
			}
			return engine.Result{Outputs: output, Order: []string{"n1", "n0"}}, nil
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	vars := engine.NewPool()
	put(t, vars, engine.Selector{"start", "query"}, "input")
	edges := map[string]bool{}
	done := map[string]bool{}
	updates := map[string]bool{}
	outcome, err := (engine.Engine{Registry: registry, Parallelism: 2}).Run(ctx, p, vars, func(_ context.Context, e engine.Event) error {
		switch e.Kind {
		case engine.NodeRunStarted:
			if e.NodeID == "end" && (!done["n0"] || !done["n1"] || len(edges) != 4) {
				t.Error("early join")
			}
		case engine.FrameVariablesUpdated:
			updates[e.NodeID] = true
			if e.NodeID == "end" && e.Writes[0].Selector[1] != "n1" {
				t.Error("lost output order")
			}
		case engine.GraphEdgeTaken:
			if edges[e.Edge.ID] || !updates[e.Edge.Source] || done[e.Edge.Source] {
				t.Error("invalid traversal order")
			}
			edges[e.Edge.ID] = true
		case engine.NodeRunSucceeded:
			done[e.NodeID] = true
			if e.NodeID == "n1" {
				if endCalls.Load() != 0 {
					t.Error("join ran with one pending edge")
				}
				close(left)
			}
		}
		return nil
	})
	if err != nil || outcome.Status != engine.Succeeded || outcome.Steps != 4 || outcome.Outputs["n0"] != "n0:input" || outcome.Outputs["n1"] != "n1:input" || endCalls.Load() != 1 {
		t.Fatal(outcome, err)
	}
}

func TestBoundedParallelDispatch(t *testing.T) {
	const width, limit = 48, 4
	p := parallelPlan(t, width)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var active, peak, runs, ends atomic.Int32
	barrier := make(chan struct{})
	var once sync.Once
	reg := engine.Registry{
		key("start"): passthrough,
		key("code"): func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); old < n; old = peak.Load() {
				if peak.CompareAndSwap(old, n) {
					break
				}
			}
			if n == limit {
				once.Do(func() { close(barrier) })
			}
			select {
			case <-ctx.Done():
				return engine.Result{}, ctx.Err()
			case <-barrier:
			}
			runs.Add(1)
			return engine.Result{Outputs: engine.Fields{"value": in.Node.ID}, Usage: engine.Usage{Prompt: 2, Completion: 1, Total: 3}}, nil
		},
		key("end"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			ends.Add(1)
			if runs.Load() != width || active.Load() != 0 {
				return engine.Result{}, errors.New("predecessor still active")
			}
			for i := range width {
				id := fmt.Sprintf("n%d", i)
				if in.Variables.ByPrefix(id)["value"] != id {
					return engine.Result{}, fmt.Errorf("missing %s", id)
				}
			}
			return engine.Result{}, nil
		},
	}
	var sinkActive atomic.Bool
	seen := map[string]bool{}
	out, err := (engine.Engine{Registry: reg, Parallelism: limit}).Run(ctx, p, nil, func(_ context.Context, e engine.Event) error {
		if !sinkActive.CompareAndSwap(false, true) {
			t.Error("parallel observers")
		}
		defer sinkActive.Store(false)
		if e.Kind == engine.NodeRunStarted {
			if e.Attempt != 1 || e.InvocationID == "" || seen[e.InvocationID] {
				t.Error("identity reused")
			}
			seen[e.InvocationID] = true
		}
		return nil
	})
	if err != nil || active.Load() != 0 || peak.Load() != limit || runs.Load() != width || ends.Load() != 1 || out.Usage.Total != width*3 || len(seen) != width+2 {
		t.Fatal(out, err, "peak", peak.Load(), "active", active.Load(), "ends", ends.Load())
	}
}

func TestRunEventLifecycle(t *testing.T) {
	p := parallelPlan(t, 1)
	progress := make(chan struct{})
	var seen []engine.EventKind
	var chunks []string
	var sequence int64
	var runID string
	var produced atomic.Int32
	code := func(ctx context.Context, call engine.Invocation, emit engine.Emit) (engine.Result, error) {
		for i, part := range []string{"hello", " Go", ""} {
			produced.Add(1)
			if err := emit(engine.Chunk{Selector: engine.Selector{call.Node.ID, "text"}, Text: part, Final: i == 2}); err != nil {
				return engine.Result{}, err
			}
			if i == 0 {
				close(progress)
			}
		}
		return engine.Result{Outputs: engine.Fields{"text": "hello Go"}, Usage: engine.Usage{Prompt: 10, Completion: 5}}, nil
	}
	end := func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		v, err := in.Variables.Require(engine.Selector{"n0", "text"}, engine.String)
		return engine.Result{Inputs: engine.Fields{"text": v.Text()}, Outputs: engine.Fields{"answer": v.Text()}}, err
	}
	sink := func(ctx context.Context, e engine.Event) error {
		if e.RunID == "" || runID != "" && e.RunID != runID || e.Sequence != sequence+1 {
			t.Error("broken sequence")
		}
		runID, sequence = e.RunID, e.Sequence
		seen = append(seen, e.Kind)
		switch e.Kind {
		case engine.FrameStarted:
			if e.RootID != "start" || e.FrameID != "root" {
				t.Error("frame identity")
			}
		case engine.NodeRunStreamChunk:
			if len(chunks) == 0 {
				select {
				case <-progress:
					t.Error("producer advanced before acknowledgement")
				case <-time.After(15 * time.Millisecond):
				case <-ctx.Done():
					return ctx.Err()
				}
				if produced.Load() != 1 {
					t.Error("unbounded producer")
				}
			}
			if e.Chunk.Final != (len(chunks) == 2) || e.NodeID != "n0" || e.Chunk.Selector[1] != "text" {
				t.Error("chunk attribution")
			}
			chunks = append(chunks, e.Chunk.Text)
		case engine.NodeRunSucceeded:
			e.Result.Outputs["text"] = "changed"
		case engine.GraphRunSucceeded:
			if e.Outcome.Usage.Total != 15 || e.Outcome.Steps != 3 || e.Outcome.Outputs["answer"] != "hello Go" {
				t.Error("final state")
			}
			e.Outcome.Outputs["answer"] = "changed"
		}
		return nil
	}
	out, err := (engine.Engine{Registry: engine.Registry{key("start"): passthrough, key("code"): code, key("end"): end}}).Run(t.Context(), p, nil, sink)
	if err != nil || out.Outputs["answer"] != "hello Go" || strings.Join(chunks, "") != "hello Go" || !slices.Equal(seen, []engine.EventKind{
		engine.GraphRunStarted, engine.FrameStarted, engine.NodeRunStarted, engine.GraphEdgeTaken, engine.NodeRunSucceeded,
		engine.NodeRunStarted, engine.NodeRunStreamChunk, engine.NodeRunStreamChunk, engine.NodeRunStreamChunk, engine.FrameVariablesUpdated, engine.GraphEdgeTaken, engine.NodeRunSucceeded,
		engine.NodeRunStarted, engine.FrameVariablesUpdated, engine.NodeRunSucceeded, engine.FrameFinished, engine.GraphRunSucceeded,
	}) {
		t.Fatal(out, err, seen)
	}
}

func TestRunFailureDrainsWorkers(t *testing.T) {
	p := parallelPlan(t, 2)
	for _, mode := range []string{"error", "panic", "sink", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			deadline, stop := context.WithTimeout(t.Context(), 4*time.Second)
			defer stop()
			ctx, cancel := context.WithCancelCause(deadline)
			defer cancel(nil)
			started := make(chan struct{})
			var active atomic.Int32
			cause := errors.New("interrupted")
			code := func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
				active.Add(1)
				defer active.Add(-1)
				if in.Node.ID == "n1" {
					close(started)
					<-ctx.Done()
					return engine.Result{}, ctx.Err()
				}
				select {
				case <-started:
				case <-ctx.Done():
					return engine.Result{}, ctx.Err()
				}
				switch mode {
				case "error":
					return engine.Result{}, &engine.NodeError{Type: "CodeNodeError", Message: "bad code"}
				case "panic":
					panic("private input")
				default:
					return engine.Result{}, emit(engine.Chunk{Selector: engine.Selector{"n0", "result"}, Text: "pending"})
				}
			}
			var failed, frames, terminals int
			var terminal engine.Event
			sink := func(_ context.Context, e engine.Event) error {
				if terminals > 0 || e.NodeID == "end" {
					t.Errorf("unexpected event %v", e.Kind)
				}
				switch e.Kind {
				case engine.NodeRunFailed:
					failed++
					if mode == "panic" && (e.ErrorType != "ExecutorPanic" || strings.Contains(e.Error, "private")) {
						t.Error("executor panic leaked")
					}
					if mode == "error" && e.ErrorType != "CodeNodeError" {
						t.Error(e.ErrorType)
					}
				case engine.NodeRunStreamChunk:
					if mode == "sink" {
						return cause
					}
					cancel(cause)
				case engine.FrameFinished:
					frames++
					if active.Load() != 0 {
						t.Error("unfinished calls at frame close")
					}
				}
				if e.Terminal() {
					terminals++
					terminal = e
				}
				return nil
			}
			reg := engine.Registry{key("start"): passthrough, key("code"): code, key("end"): passthrough}
			out, err := (engine.Engine{Registry: reg}).Run(ctx, p, nil, sink)
			if err == nil || deadline.Err() != nil || frames != 1 || terminals != 1 || out.Steps != 3 || terminal.Outcome.Status != out.Status || active.Load() != 0 {
				t.Fatal(out, err, terminal.Kind)
			}
			if mode == "cancel" {
				if terminal.Kind != engine.GraphRunAborted || !errors.Is(err, cause) {
					t.Fatal(out, err)
				}
			} else if terminal.Kind != engine.GraphRunFailed {
				t.Fatal(out, err)
			}
			if mode == "sink" && !errors.Is(err, cause) {
				t.Error("sink error lost")
			}
			if (mode == "panic" || mode == "error") && (failed != 1 || out.Exceptions != 1) {
				t.Fatal(failed, out)
			}
		})
	}
	missing, err := (engine.Engine{}).Run(t.Context(), p, nil, nil)
	if err == nil || missing.Status != engine.Failed || !strings.Contains(missing.Error, "no executor for start") {
		t.Fatal(missing, err)
	}
}

func TestIndependentParallelRuns(t *testing.T) {
	p := parallelPlan(t, 3)
	e := engine.Engine{Registry: engine.Registry{
		key("start"): passthrough,
		key("code"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			return engine.Result{Outputs: in.Variables.ByPrefix("start")}, nil
		},
		key("end"): func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			return engine.Result{Outputs: engine.Fields{"items": []engine.Fields{in.Variables.ByPrefix("n2")}}}, nil
		},
	}}
	var wg sync.WaitGroup
	var ids sync.Map
	for i := range 32 {
		pool := engine.NewPool()
		value := fmt.Sprint(i)
		put(t, pool, engine.Selector{"start", "value"}, value)
		wg.Go(func() {
			out, err := e.Run(t.Context(), p, pool, func(_ context.Context, event engine.Event) error {
				if event.Kind == engine.NodeRunSucceeded && event.NodeID == "end" {
					event.Result.Outputs["items"].([]any)[0].(engine.Fields)["value"] = "changed"
				}
				return nil
			})
			if err != nil || out.Steps != 5 || out.Outputs["items"].([]any)[0].(engine.Fields)["value"] != value {
				t.Error(out, err)
			}
			if _, found := ids.LoadOrStore(out.RunID, true); found {
				t.Error("duplicate run identity")
			}
		})
	}
	wg.Wait()
}
