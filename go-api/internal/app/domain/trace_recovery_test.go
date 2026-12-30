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
		if WorkflowTraceDue(status, time.Time{}, at) || WorkflowTraceDue(status, at, at.Add(time.Second)) || !WorkflowTraceDue(status, at, at.Add(5*time.Second)) {
			t.Fatal(status)
		}
	}
	if WorkflowTraceDue("paused", at, at.Add(time.Hour)) {
		t.Fatal("paused workflow")
	}
}
