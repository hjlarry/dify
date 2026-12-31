package conversation_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

const investigationPath = "agent/knowledge/investigations"

func TestAgentInvestigationCallbacks(t *testing.T) {
	h := newHost(t, greeting)
	second := uuid.NewString()
	config := strings.Replace(nativeSpace(controlSpace), `"description":"Guide"}`, `"description":"Guide"},{"id":"other","name":"Notes","control_space_id":"`+second+`"}`, 1)
	turn, c := h.callbackTurn(config)
	ctx := t.Context()
	if err := h.s.StopTask(ctx, turn.Caller, turn.Task); err != nil {
		t.Fatal(err)
	}
	h.exec(`DELETE FROM go_message_tasks WHERE task_id=$1`, turn.Task)
	body := spaceBody(c)
	body["bindings"] = append(body["bindings"].([]obj), obj{"id": "other", "name": "Notes", "control_space_id": second})
	body["investigation_id"], body["query"], body["answer"], body["status"] = uuid.NewString(), "why?", "answer", "completed"
	attempt := func(id string) obj {
		return obj{"command_id": uuid.NewString(), "control_space_id": id, "command": "search", "started_at_ms": 0, "elapsed_ms": 12, "outcome": "evidence", "evidence": id, "authorization_fingerprint": strings.Repeat("a", 64)}
	}
	first, next := attempt(controlSpace), attempt(second)
	body["attempts"] = []obj{first, next}
	call := func(want int) obj {
		t.Helper()
		var out obj
		if err := json.Unmarshal(h.inner(investigationPath, "test-inner", body, want), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	h.inner(investigationPath, "", body, 404)
	call(503)
	s := h.s.Workflows.Knowledge
	fingerprint := strings.Repeat("a", 64)
	issued := 0
	var err error
	s.Spaces, err = datasets.NewSpaceGateway("https://example.org", func(_ context.Context, a knowledge.SpaceAccess) (knowledge.SpaceGrant, error) {
		if a.Channel != "agent" || a.App != c.App || a.Operation != "captureAgentKnowledgeInvestigation" {
			t.Fatal("wrong scope")
		}
		issued++
		return knowledge.SpaceGrant{SpaceAccess: a, Space: "space", Token: "token", Trace: "trace", Fingerprint: fingerprint}, nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	deliveries := map[string]int{}
	s.SendInvestigation = func(ctx context.Context, g knowledge.SpaceGrant, r knowledge.SpaceReport) error {
		if len(r.Attempts) != 1 || r.Attempts[0].Evidence != g.Control || r.Answer != "answer" {
			t.Fatal("leaked unrelated evidence")
		}
		deliveries[g.Control]++
		if g.Control == second {
			return knowledge.ErrRetrieval
		}
		return nil
	}
	next["elapsed_ms"] = -1
	call(400)
	next["elapsed_ms"] = 2
	next["control_space_id"] = uuid.NewString()
	if call(403)["code"] != "KNOWLEDGE_SCOPE_MISMATCH" {
		t.Fatal("unbound")
	}
	next["control_space_id"] = second
	for attempt := range 2 {
		if call(202)["accepted"] != true {
			t.Fatalf("admission attempt %d was rejected", attempt+1)
		}
	}
	if h.count("go_agent_investigations") != 2 || issued != 0 {
		t.Fatal("incorrect admission")
	}
	body["answer"] = "changed"
	call(400)
	run := func(found bool) {
		t.Helper()
		if got, err := h.s.RunInvestigation(ctx); err != nil || got != found {
			t.Fatal(got, err)
		}
	}
	run(true)
	run(true)
	run(false)
	if issued != 2 || deliveries[controlSpace] != 1 || deliveries[second] != 1 || h.count("go_agent_investigations WHERE state='ready' AND payload IS NOT NULL") != 1 {
		t.Fatal("incorrect partial failure")
	}
	fingerprint = strings.Repeat("b", 64)
	h.exec(`UPDATE go_agent_investigations SET available_at=now() WHERE state='ready'`)
	run(true)
	if issued != 3 || deliveries[second] != 1 || h.count("go_agent_investigations WHERE payload IS NULL") != 2 || h.count("go_agent_investigations WHERE state='rejected'") != 1 {
		t.Fatal("stale evidence delivered")
	}
}

func TestWorkflowInvestigationRechecksBinding(t *testing.T) {
	h := newHost(t, greeting)
	_, c := h.callbackNode(nativeSpace(controlSpace))
	issued := h.spaceGateway("https://example.org")
	body := spaceBody(c)
	body["investigation_id"], body["query"], body["status"] = uuid.NewString(), "why?", "interrupted"
	body["attempts"] = []obj{{"command_id": uuid.NewString(), "control_space_id": controlSpace, "command": "search", "started_at_ms": 0, "elapsed_ms": 0, "outcome": "error"}}
	h.inner(investigationPath, "test-inner", body, 202)
	h.exec(`UPDATE workflow_agent_node_bindings SET current_snapshot_id=$1 WHERE agent_id=$2`, uuid.NewString(), c.Agent)
	if ok, err := h.s.RunInvestigation(t.Context()); !ok || err != nil || len(issued) != 0 || h.count("go_agent_investigations WHERE state='rejected'") != 1 {
		t.Fatal(ok, err)
	}
}
