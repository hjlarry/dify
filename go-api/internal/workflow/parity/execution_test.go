package parity

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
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
		r["reason"] = e.Reason
		if e.RootID != "" {
			r["root_node_id"] = e.RootID
		}
		if e.ParentFrameID != "" {
			r["parent_frame_id"] = e.ParentFrameID
			if e.Index >= 0 {
				r["index"] = e.Index
			}
		}
	case engine.NodeRunIterationStarted, engine.NodeRunLoopStarted:
		r["inputs"] = e.Result.Inputs
	case engine.NodeRunIterationNext, engine.NodeRunLoopNext:
		r["index"] = e.Index
	case engine.NodeRunIterationSucceeded, engine.NodeRunIterationFailed, engine.NodeRunLoopSucceeded, engine.NodeRunLoopFailed:
		r["inputs"], r["outputs"] = e.Result.Inputs, e.Result.Outputs
		if e.Error != "" {
			r["error"] = e.Error
		}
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
	case engine.GraphRunPaused:
		r["outputs"], r["reasons"] = e.Outcome.Outputs, e.Outcome.Reasons
	case engine.NodeRunSucceeded, engine.NodeRunPauseRequested, nodes.FormFilled, nodes.FormTimeout, engine.NodeRunFailed, engine.NodeRunException, engine.NodeRunRetry:
		if e.Kind == engine.NodeRunPauseRequested {
			r["reason"] = e.PauseReason
		}
		if e.Kind == nodes.FormFilled {
			r["action_id"] = e.Result.Handle
		}
		if e.RetryIndex > 0 {
			r["retry_index"] = e.RetryIndex
		}
		r["status"], r["error_type"], r["edge_source_handle"] = e.Status, e.ErrorType, e.Result.Handle
		r["inputs"], r["outputs"] = e.Result.Inputs, e.Result.Outputs
		if e.Result.Usage.Total > 0 {
			r["usage"] = e.Result.Usage
		}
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

var uuidPattern = regexp.MustCompile(`\b[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}\b`)

type identities map[string]string

func normalized(t *testing.T, src []record) []record { return identities{}.records(t, src) }
func (ids identities) records(t *testing.T, src []record) []record {
	t.Helper()
	data, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	// The recorder assigns one stable ordinal to each distinct UUID.
	data = uuidPattern.ReplaceAllFunc(data, func(raw []byte) []byte {
		id := string(raw)
		if ids[id] == "" {
			ids[id] = fmt.Sprintf("00000000-0000-4000-8000-%012d", len(ids)+1)
		}
		return []byte(ids[id])
	})
	var dst []record
	if err = json.Unmarshal(data, &dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

// The same deterministic sandbox boundary is used by the reference runner.
// It does not inspect recorded outputs, node order, or expected events.
type sandbox struct {
	mu        sync.Mutex
	calls     []record
	failures  int
	responses map[string]json.RawMessage
	reverse   bool
	turn      [3]chan struct{}
}

func (s *sandbox) Render(_ context.Context, source string, in engine.Fields) (string, error) {
	if source != "Hello {{ text }}!" {
		return "", fmt.Errorf("unexpected template")
	}
	return fmt.Sprintf("Hello %v!", in["text"]), nil
}

func (s *sandbox) Execute(ctx context.Context, language, code string, inputs engine.Fields) (engine.Fields, error) {
	if language != "python3" {
		return nil, fmt.Errorf("unexpected sandbox language: %s", language)
	}
	outputs := engine.Fields{"result": fmt.Sprintf("%s(%v)", code, inputs["arg"])}
	if code == "code_inner_node" {
		n := inputs["arg1"].(int64)
		pos := n - 1
		if s.reverse {
			pos = 3 - n
		}
		select {
		case <-s.turn[pos]:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if pos < 2 {
			defer close(s.turn[pos+1])
		}
		outputs["result"] = []int64{n, n * 10}
	}
	if code == "code_node" {
		outputs["result"] = []int64{1, 2, 3}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == "code_inner_node" && inputs["arg1"] == int64(2) && !s.reverse {
		s.calls = append(s.calls, record{"code": code, "inputs": inputs})
		return nil, &engine.NodeError{Type: "CodeNodeError", Message: "bad item"}
	}
	if len(s.calls) < s.failures {
		s.calls = append(s.calls, record{"code": code, "inputs": inputs})
		return nil, &engine.NodeError{Type: "CodeNodeError", Message: "service unavailable"}
	}
	s.calls = append(s.calls, record{"code": code, "inputs": inputs, "outputs": outputs})
	return outputs, nil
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
	var workflowConfig struct {
		Conversation []json.RawMessage `json:"conversation_variables"`
	}
	if err := json.Unmarshal(c.Case.Workflow, &workflowConfig); err != nil {
		t.Fatal(err)
	}
	conversation := map[string]json.RawMessage{}
	for _, raw := range workflowConfig.Conversation {
		var def struct{ Name string }
		if err := json.Unmarshal(raw, &def); err != nil {
			t.Fatal(err)
		}
		conversation[def.Name] = raw
	}
	stored, err := json.Marshal(conversation)
	if err != nil {
		t.Fatal(err)
	}
	// The recorder serializes maps in sorted order. Preserve the call order
	// used by cases.py when constructing the original variable pool.
	inputOrder := []string{"query"}
	if c.Case.Name == "list_order" {
		inputOrder = []string{"values", "query"}
	}
	vars, err := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{
		Tenant: "test_tenant", Conversation: string(stored), Inputs: inputs, InputOrder: inputOrder,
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
	box := &sandbox{failures: c.Case.Failures, responses: c.Case.Responses, reverse: c.Case.Control == "flat" || c.Case.Control == "nested"}
	for i := range box.turn {
		box.turn[i] = make(chan struct{})
	}
	close(box.turn[0])
	e := engine.Engine{Registry: engine.Registry{
		{Type: "variable-aggregator", Version: "1"}: nodes.Aggregate,
		{Type: "list-operator", Version: "1"}:       nodes.ListOperator,
		{Type: "trigger-schedule", Version: "1"}:    nodes.Trigger(nil),
		{Type: "trigger-plugin", Version: "1"}:      nodes.Trigger(nil),
		{Type: "trigger-webhook", Version: "1"}:     nodes.Trigger(nil),
		{Type: "loop", Version: "1"}:                nodes.Loop,
		{Type: "loop-end", Version: "1"}:            nodes.LoopEnd,
		{Type: "assigner", Version: "1"}:            nodes.AssignV1,
		{Type: "assigner", Version: "2"}:            nodes.AssignV2,
		{Type: "iteration", Version: "1"}:           nodes.Iteration,
		{Type: "answer", Version: "1"}:              nodes.Answer,
		{Type: "llm", Version: "1"}:                 box.llm,
		{Type: "start", Version: "1"}:               nodes.Start,
		{Type: "if-else", Version: "1"}:             nodes.IfElse,
		{Type: "end", Version: "1"}:                 nodes.End,
		{Type: "code", Version: "1"}:                nodes.Code(box, nodes.DefaultCodeLimits()),
		{Type: "template-transform", Version: "1"}:  nodes.TemplateTransform(box, 0),
	}}
	if len(c.Case.Child) > 0 {
		child, err := workflow.CompileDSL(c.Case.Child, "")
		if err != nil {
			t.Fatal(err)
		}
		limit := 5
		if c.Case.Control == "depth_limit" {
			limit = 0
		}
		e.Registry[engine.Key{Type: "tool", Version: "1"}] = nodes.WorkflowTool(limit, func(ctx context.Context, in engine.Invocation) (nodes.WorkflowSource, error) {
			sys := in.Variables.ByPrefix("sys")
			sys["app_id"], sys["workflow_id"] = "source-app", "source-workflow"
			vars, err := workflow.NewRunPool(ctx, child, workflow.Bootstrap{Tenant: "test_tenant", System: sys}, nil)
			return nodes.WorkflowSource{ID: "source-workflow", Plan: child, Pool: vars, Registry: e.Registry}, err
		})
	}
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	switch c.Case.Control {
	case "step_limit":
		e.MaxSteps = 1
	case "time_limit":
		e.MaxTime = time.Second
	}
	var got, visible, hidden []record
	stream := engine.NewResponseStream(plan, func(_ context.Context, e engine.Event) error {
		visible = append(visible, capture(e))
		return nil
	})
	out, err := e.Run(ctx, plan, pool, func(ctx context.Context, event engine.Event) error {
		if err := stream.Observe(ctx, event); err != nil {
			return err
		}
		if event.Hidden && strings.HasPrefix(string(event.Kind), "NodeRun") {
			hidden = append(hidden, capture(event))
		} else {
			got = append(got, capture(event))
		}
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
	ids := identities{}
	if err := compareGroups("child", c.Expected.Hidden, ids.records(t, hidden)); err != nil {
		t.Fatal(err)
	}
	got = ids.records(t, got)
	want := c.Expected.Phases[0]
	if err := validateOrder(got); err != nil {
		t.Fatal(err)
	}
	if err := compareGroups("raw", want.Raw, got); err != nil {
		t.Fatal(err)
	}
	if err := compareRecords("visible", want.Visible, ids.records(t, visible)); err != nil {
		t.Fatal(err)
	}
	if want.Steps != out.Steps || int64(want.Tokens) != out.Usage.Total {
		t.Fatal("unexpected steps or tokens", out)
	}
	return normalized(t, box.calls)
}

func TestGraphonSchedulerParity(t *testing.T) {
	corpus := corpusFor(t)
	for _, name := range []string{"draft", "published", "end_legacy", "diamond", "files", "nested_null", "isolated_alpha", "isolated_beta", "all_skipped", "retry_then_ok", "retry_exhausted", "fail_branch", "default_value", "issue_170", "parallel_reverse", "repeated_selector", "live_join", "other_join", "skipped_answer", "structured_llm", "iteration_flat", "iteration_nested", "iteration_continue_on_error", "iteration_terminated", "iteration_remove_abnormal_output", "conversation_v1", "conversation_v2", "loop_break", "loop_answer", "nested_workflow", "depth_limit", "trigger_schedule", "trigger_plugin", "trigger_webhook", "list_order", "template_aggregate", "legacy_aggregate"} {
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

// The pinned Dify mock sends words with their leading spaces followed by
// one empty final chunk. It returns usage independently of chunk count.
func (s *sandbox) llm(_ context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
	var outputs engine.Fields
	if err := json.Unmarshal(s.responses[in.Node.ID], &outputs); err != nil {
		return engine.Result{}, err
	}
	s.mu.Lock()
	s.calls = append(s.calls, record{"node": in.Node.ID, "outputs": outputs})
	s.mu.Unlock()
	var order []string
	if text, ok := outputs["text"].(string); ok {
		order = append(order, "text")
		path := engine.Selector{in.Node.ID, "text"}
		for i, word := range strings.Split(text, " ") {
			if i > 0 {
				word = " " + word
			}
			if err := emit(engine.Chunk{Selector: path, Text: word}); err != nil {
				return engine.Result{}, err
			}
		}
		if err := emit(engine.Chunk{Selector: path, Final: true}); err != nil {
			return engine.Result{}, err
		}
	}
	for _, key := range slices.Sorted(maps.Keys(outputs)) {
		if key != "text" {
			order = append(order, key)
		}
	}
	return engine.Result{Inputs: engine.Fields{"mock": "inputs"}, Outputs: outputs, Order: order, Usage: engine.Usage{Prompt: 10, Completion: 5, Total: 15}}, nil
}
