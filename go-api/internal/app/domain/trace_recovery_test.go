package domain

import (
	"testing"
	"time"
)

func TestTraceRecoveryEvidence(t *testing.T) {
	at := time.Unix(1000, 0)
	latency := 0.
	usage := map[string]any{"prompt_tokens": 0, "completion_tokens": 2}
	m := TraceCompletion{AgentApp: true, CaptureAgent: true, Created: at.Add(-time.Second), Updated: at, Status: "normal", Latency: &latency,
		Metadata: map[string]any{"usage": usage, "reasoning": nil, "annotation_reply": nil, "retriever_resources": nil}}
	check := func(seconds int, due bool, want string) {
		t.Helper()
		if ok, code := m.Due(at.Add(time.Duration(seconds)*time.Second), 180*time.Second); ok != due || code != want {
			t.Fatal(seconds, ok, code)
		}
	}
	check(600, false, "")
	m.HasRequired = true
	m.LastFinal = at.Add(4 * time.Second)
	check(8, false, "")
	check(9, true, "")
	usage["prompt_tokens"] = true
	check(184, false, "")
	check(185, false, "business_terminal_not_persisted")
	usage["prompt_tokens"] = 0
	m.Status = "paused"
	check(600, false, "")
	m.Metadata["agent_stop_requested"] = true
	check(185, false, "business_terminal_not_persisted")
	m.Pending = true
	check(180, false, "")
	check(181, false, "agent_trace_collection_incomplete")
	delete(m.Metadata, "agent_stop_requested")
	m.Status, m.Failure = "error", "run failed"
	check(181, false, "agent_trace_collection_incomplete")
	m.Pending = false
	check(9, true, "")
	for _, status := range []string{"succeeded", "partial-succeeded", "failed", "stopped"} {
		w := WorkflowTerminal{Status: status}
		if w.TraceDue(at, true) || w.TraceDue(at, false) {
			t.Fatal("missing end time", status)
		}
		w.End = at
		if !w.TraceDue(at, true) || w.TraceDue(at.Add(time.Second), false) || !w.TraceDue(at.Add(5*time.Second), false) {
			t.Fatal(status)
		}
	}
	w := WorkflowTerminal{Status: "paused", End: at}
	if w.TraceDue(at, true) || w.TraceDue(at.Add(time.Hour), false) {
		t.Fatal("paused workflow")
	}
}

func TestTraceDirectMessage(t *testing.T) {
	for _, v := range []any{nil, "", "   ", "null", `""`, []any{}, map[string]any{}, " [] ", "{}"} {
		if !emptyTraceInput(v) {
			t.Errorf("empty prompt %#v", v)
		}
	}
	for _, v := range []any{false, 0, "0", "nulls", `" "`, "prompt", []any{false}, map[string]any{"key": nil}} {
		if emptyTraceInput(v) {
			t.Errorf("lost prompt %#v", v)
		}
	}
	m := TraceMessage{Message: MessageTerminal{Outputs: "partial", Inputs: "[]"}, Query: "query"}
	now := time.Now()
	got := m.RuntimeTerminal("succeeded", "final", now)
	if got.End != now || got.Outputs != "final" || got.Inputs.(map[string]any)["query"] != "query" || got.Failure != "" {
		t.Fatal(got)
	}
	got = m.RuntimeTerminal("failed", "uncommitted", now)
	if got.Outputs != "partial" || got.Failure != "Agent message failed" {
		t.Fatal(got)
	}
}
