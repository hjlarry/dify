package repo_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func checkpointRun(t *testing.T, s repo.Runs) (domain.CallWork, domain.AgentSession, domain.AgentEvent) {
	t.Helper()
	w := childDispatch(t, s)
	session, err := openTestChild(t, s, w, &childAllocation{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := strings.ReplaceAll(uuid.NewString(), "-", "")
	if err = s.StartCall(t.Context(), w.CallPermit, run); err != nil {
		t.Fatal(err)
	}
	w, err = s.ReadDispatch(t.Context(), w.CallPermit)
	if err != nil {
		t.Fatal(err)
	}
	event := domain.AgentEvent{Run: run, Type: "run_succeeded", ID: "1-1", Fingerprint: strings.Repeat("a", 64), Data: map[string]any{
		"usage":            map[string]any{"prompt_tokens": 4, "completion_tokens": 3},
		"session_snapshot": map[string]any{"schema_version": 2, "layers": map[string]any{"private": "internal"}},
		"output":           map[string]any{"answer": "结果", "ticket": "confidential"},
	}}
	return w, session, event
}

func TestAgentChildCheckpoint(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	w, session, event := checkpointRun(t, s)
	d := w.CallPermit
	ctx := t.Context()
	invalid := event
	invalid.Run = uuid.NewString()
	if err := s.CheckpointChild(ctx, d, invalid); !errors.Is(err, domain.ErrCallCheckpoint) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE messages ADD CONSTRAINT inject CHECK(false) NOT VALID`)
	if err := s.CheckpointChild(ctx, d, event); err == nil {
		t.Fatal("injected failure")
	}
	var empty bool
	if err := s.Pool.QueryRow(ctx, `SELECT session_snapshot IS NULL FROM agent_workspace_bindings WHERE id=$1`, session.Participant).Scan(&empty); err != nil || !empty {
		t.Fatal(empty, err)
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE messages DROP CONSTRAINT inject`)
	for range 2 {
		if err := s.CheckpointChild(ctx, d, event); err != nil {
			t.Fatal(err)
		}
	}
	invalid = event
	invalid.Fingerprint = strings.Repeat("b", 64)
	if err := s.CheckpointChild(ctx, d, invalid); !errors.Is(err, domain.ErrCallCheckpoint) {
		t.Fatal(err)
	}
	var query, answer, metadata, snapshot string
	if err := s.Pool.QueryRow(ctx, `SELECT m.query,m.answer,m.message_metadata,b.session_snapshot FROM messages m
 JOIN conversations c ON c.id=m.conversation_id AND m.app_id=c.app_id JOIN agent_workspace_bindings b ON c.agent_workspace_binding_id=b.id
 WHERE m.id=$1 AND m.from_end_user_id=$2 AND m.from_account_id IS NULL AND m.agent_based AND m.app_mode='agent'`, w.ID, w.Parent.User).Scan(&query, &answer, &metadata, &snapshot); err != nil {
		t.Fatal(err)
	}
	var receipt domain.NativeReceipt
	if json.Unmarshal([]byte(metadata), &receipt) != nil || receipt.Association != w.Association() || receipt.Fingerprint != event.Fingerprint ||
		!strings.Contains(query, "请查") || !strings.Contains(answer, "结果") || !strings.Contains(snapshot, "internal") {
		t.Fatal("missing checkpoint fields")
	}
	for _, secret := range []string{"confidential", "private", "internal", w.Token} {
		if strings.Contains(query+answer+metadata, secret) {
			t.Fatal("private content in history")
		}
	}
	if err := s.RecordChildUsage(ctx, d, event); err != nil {
		t.Fatal(err)
	}
	event.Data["usage"] = map[string]any{"prompt_tokens": 10, "completion_tokens": 10, "total_price": "1.25"}
	if err := s.RecordChildUsage(ctx, d, event); err != nil {
		t.Fatal(err)
	}
	if err := s.Pool.QueryRow(ctx, `SELECT cost IS NULL AND currency IS NULL AND total_tokens=7 AND prompt_tokens=4 AND completion_tokens=3
 FROM agent_call_execution_usage WHERE tenant_id=$1 AND call_id=$2`, w.Parent.Tenant, w.ID).Scan(&empty); err != nil || !empty {
		t.Fatal(err)
	}
}

func TestAgentChildLateCheckpoint(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	w, session, event := checkpointRun(t, s)
	ctx := t.Context()
	event.Type = "run_cancelled"
	event.Data["usage"] = map[string]any{"prompt_tokens": 4, "total_price": "0.000000000000000057", "currency": "USD"}
	if err := s.RecordChildUsage(ctx, w.CallPermit, event); err != nil {
		t.Fatal(err)
	}
	var valid bool
	if err := s.Pool.QueryRow(ctx, `SELECT cost=0.000000000000000057 AND currency='USD' FROM agent_call_execution_usage WHERE call_id=$1`, w.ID).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_workspace_bindings SET status='retired' WHERE id=$1`, session.Participant)
	pgtest.Exec(t, s.Pool, `UPDATE agent_workspaces SET status='retired',active_guard=NULL WHERE id=$1`, session.Workspace)
	if err := s.CheckpointChild(ctx, w.CallPermit, event); !errors.Is(err, domain.ErrCallCheckpoint) {
		t.Fatal(err)
	}
	if err := s.CloseCallParent(ctx, w.Parent); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckpointChild(ctx, w.CallPermit, event); err != nil {
		t.Fatal(err)
	}
	if err := s.Pool.QueryRow(ctx, `SELECT m.status='error' AND m.error='native_run_stopped' AND m.answer='' AND b.session_snapshot IS NULL
 FROM messages m,agent_workspace_bindings b WHERE m.id=$1 AND b.id=$2`, w.ID, session.Participant).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
}
