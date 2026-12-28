package parity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

// Capture the same fields as record.py. Run, invocation and timestamp
// identities are deliberately local to the implementation under test.
func capture(e engine.Event) record {
	r := record{"kind": e.Kind}
	if e.FrameID != "" {
		r["frame_id"] = e.FrameID
	}
	if e.NodeID != "" {
		r["node_id"] = e.NodeID
		if e.Kind != engine.FrameVariablesUpdated {
			r["node_type"], r["node_version"] = e.NodeType, e.NodeVersion
		}
	}
	switch e.Kind {
	case engine.GraphRunStarted:
		r["reason"] = e.Reason
	case engine.FrameStarted:
		r["reason"], r["root_node_id"] = e.Reason, e.RootID
	case engine.FrameFinished:
		r["outcome"] = e.Status
		if e.Error != "" {
			r["error"] = e.Error
		}
	case engine.FrameVariablesUpdated:
		writes := make([]record, 0, len(e.Writes))
		for _, w := range e.Writes {
			writes = append(writes, record{"type": w.Value.Kind(), "selector": w.Selector, "value": w.Value.Raw()})
		}
		r["writes"] = writes
	case engine.GraphEdgeTaken, engine.GraphEdgeSkipped:
		r["edge_id"], r["source_node_id"], r["target_node_id"], r["source_handle"] = e.Edge.ID, e.Edge.Source, e.Edge.Target, e.Edge.SourceHandle
	case engine.NodeRunStreamChunk:
		r["selector"], r["chunk"], r["is_final"] = e.Chunk.Selector, e.Chunk.Text, e.Chunk.Final
	case engine.NodeRunSucceeded, engine.NodeRunFailed, engine.NodeRunException, engine.NodeRunRetry:
		if e.RetryIndex > 0 {
			r["retry_index"] = e.RetryIndex
		}
		r["status"], r["error_type"], r["edge_source_handle"] = e.Status, e.ErrorType, e.Result.Handle
		r["inputs"], r["outputs"] = e.Result.Inputs, e.Result.Outputs
		if e.Error != "" {
			r["error"] = e.Error
		}
	case engine.GraphRunSucceeded:
		r["outputs"] = e.Outcome.Outputs
	case engine.GraphRunPartialSucceeded:
		r["outputs"], r["exceptions_count"] = e.Outcome.Outputs, e.Outcome.Exceptions
	case engine.GraphRunFailed:
		r["error"], r["exceptions_count"] = e.Error, e.Outcome.Exceptions
	case engine.GraphRunAborted:
		r["outputs"], r["reason"] = e.Outcome.Outputs, e.Reason
	}
	return r
}

func normalized(t *testing.T, src []record) []record {
	t.Helper()
	data, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	var dst []record
	if err = json.Unmarshal(data, &dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

// The same deterministic sandbox boundary is used by the reference runner.
// It does not inspect recorded outputs, node order, or expected events.
type sandbox struct {
	mu       sync.Mutex
	calls    []record
	failures int
}

func (s *sandbox) code(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	data := in.Node.Data()
	code := data["code"].(string)
	inputs := engine.Fields{}
	for _, raw := range data["variables"].([]any) {
		v := raw.(engine.Fields)
		var path engine.Selector
		for _, name := range v["value_selector"].([]any) {
			path = append(path, name.(string))
		}
		value, _ := in.Variables.Get(path)
		inputs[v["variable"].(string)] = value.Raw()
	}
	outputs := engine.Fields{"result": fmt.Sprintf("%s(%v)", code, inputs["arg"])}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.calls) < s.failures {
		s.calls = append(s.calls, record{"code": code, "inputs": inputs})
		return engine.Result{Inputs: inputs}, &engine.NodeError{Type: "CodeNodeError", Message: "service unavailable"}
	}
	s.calls = append(s.calls, record{"code": code, "inputs": inputs, "outputs": outputs})
	return engine.Result{Inputs: inputs, Outputs: outputs}, nil
}

func prepare(t *testing.T, c scenario) (*engine.Plan, *engine.Pool) {
	t.Helper()
	p, err := workflow.CompileDSL(c.Case.Workflow, "")
	if err != nil {
		t.Fatal(err)
	}
	var inputs engine.Fields
	dec := json.NewDecoder(bytes.NewReader(c.Case.Inputs))
	dec.UseNumber()
	if err := dec.Decode(&inputs); err != nil {
		t.Fatal(err)
	}
	vars, err := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{
		Tenant: "test_tenant", Inputs: inputs, InputOrder: []string{"query"},
		System: engine.Fields{"user_id": "test_user", "app_id": "test_app", "workflow_id": "test_workflow", "query": inputs["query"]},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p, vars
}

func checkExecution(t *testing.T, c scenario) {
	t.Helper()
	actual := checkTrace(t, c)
	if err := compareGroups("calls", c.Expected.Calls, actual); err != nil {
		t.Fatal(err)
	}
}

func checkTrace(t *testing.T, c scenario) []record {
	t.Helper()
	plan, pool := prepare(t, c)
	box := &sandbox{failures: c.Case.Failures}
	e := engine.Engine{Registry: engine.Registry{
		{Type: "start", Version: "1"}:   nodes.Start,
		{Type: "if-else", Version: "1"}: nodes.IfElse,
		{Type: "end", Version: "1"}:     nodes.End,
		{Type: "code", Version: "1"}:    box.code,
	}}
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	switch c.Case.Control {
	case "step_limit":
		e.MaxSteps = 1
	case "time_limit":
		e.MaxTime = time.Second
	}
	var got []record
	out, err := e.Run(ctx, plan, pool, func(_ context.Context, event engine.Event) error {
		got = append(got, capture(event))
		// Deliver queued commands at the same observed event boundary.
		// Cancellation during a blocked call is tested separately in engine.
		switch c.Case.Control {
		case "stop_active":
			if event.Kind == engine.NodeRunSucceeded && event.NodeType == "code" {
				stop(engine.Stop("stop during call"))
			}
		case "stop_retry":
			if event.Kind == engine.NodeRunRetry {
				stop(engine.Stop("stop during retry"))
			}
		case "time_limit":
			if event.Kind == engine.NodeRunSucceeded {
				time.Sleep(2 * time.Second)
			}
		}
		return nil
	})
	if (err != nil) != (out.Status == engine.Failed || out.Status == engine.Aborted) {
		t.Fatal(out, err)
	}
	got = normalized(t, got)
	want := c.Expected.Phases[0]
	if err := validateOrder(got); err != nil {
		t.Fatal(err)
	}
	if err := compareGroups("raw", want.Raw, got); err != nil {
		t.Fatal(err)
	}
	if want.Steps != out.Steps || int64(want.Tokens) != out.Usage.Total {
		t.Fatal("unexpected steps or tokens", out)
	}
	return normalized(t, box.calls)
}

func TestGraphonSchedulerParity(t *testing.T) {
	corpus := corpusFor(t)
	for _, name := range []string{"draft", "published", "end_legacy", "diamond", "files", "nested_null", "isolated_alpha", "isolated_beta", "all_skipped", "retry_then_ok", "retry_exhausted", "fail_branch", "default_value"} {
		t.Run(name, func(t *testing.T) { t.Parallel(); checkExecution(t, corpus[name]) })
	}
}

// The recorded worker can dequeue one more sandbox call before processing
// the abort command. Its result never becomes an event or a counted step.
// Detect that discrepancy explicitly. Do not perform the extra side effect
// or relax the comparison for any other workload.
func TestGraphonAbortBoundary(t *testing.T) {
	corpus := corpusFor(t)
	for name, extra := range map[string]string{"step_limit": "after", "stop_active": "after", "time_limit": "service", "stop_retry": "service"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := corpus[name]
				got := checkTrace(t, c)
				calls := c.Expected.Calls
				last := len(calls) - 1
				if last < 0 || calls[last].str("code") != extra || len(got) != last {
					t.Fatal("unexpected effects", got, calls)
				}
				if err := compareRecords("acknowledged attempts", calls[:last], got); err != nil {
					t.Fatal(err)
				}
				if compareRecords("all calls", calls, got) == nil {
					t.Fatal("replayed an unacknowledged call")
				}
			})
		})
	}
}
