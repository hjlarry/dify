package repo_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestAgentCallTemporaryWorkspace(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	p, _ := callableParent(t, s)
	p.Config.Capture = &domain.TemporaryPlan{Kind: "snapshot", Snapshot: p.Config.Snapshot, Data: map[string]any{"sealed": "test"}}
	pgtest.Exec(t, s.Pool, "UPDATE agent_call_parent_runs SET config=$1 WHERE id=$2", p.Config, p.ID)
	target := domain.CallTarget{Kind: "temporary", ID: uuid.NewString()}
	claim := func(prev string) domain.CallWork {
		t.Helper()
		receipt, err := s.AdmitCall(ctx, p, admitRequest(t, uuid.NewString(), target, prev), p.ID, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		w, err := s.InspectCall(ctx, receipt.ID)
		if err != nil {
			t.Fatal(err)
		}
		w, err = s.ClaimCall(ctx, w, domain.CallDecision{Slots: 4, Lease: time.Minute, Retry: time.Second, Snapshot: p.ID})
		if err != nil || w.Token == "" {
			t.Fatal("not claimed", err)
		}
		return w
	}
	allocator := &childAllocation{}
	open := func(w domain.CallWork) domain.AgentSession {
		t.Helper()
		sessions := usecase.AgentSessions{AgentSessionStore: repo.AgentSessions{Pool: s.Pool, Child: &w.CallPermit}, Allocator: allocator}
		if _, err := sessions.Open(ctx, w.ChildScope(p.App)); err == nil {
			t.Fatal("temporary context became an app conversation")
		}
		got, err := sessions.Open(ctx, w.TemporaryScope(p.Config.Snapshot))
		if err != nil {
			t.Fatal(err)
		}
		if got.Home != "" || got.Agent != p.Agent || got.Config != "" || got.Scope.Workspace("").OwnerType != "agent_call_context" {
			t.Fatal("parent configuration inherited")
		}
		return got
	}
	first := claim("")
	session := open(first)
	native := uuid.NewString()
	if err := s.StartCall(ctx, first.CallPermit, native); err != nil {
		t.Fatal(err)
	}
	ev := domain.AgentEvent{Type: "run_succeeded", Run: native, ID: "2", Fingerprint: strings.Repeat("a", 64), Data: map[string]any{"session_snapshot": map[string]any{"context": "saved"}}}
	for range 2 {
		if err := s.CheckpointTemporary(ctx, first.CallPermit, ev); err != nil {
			t.Fatal(err)
		}
	}
	ev.Fingerprint = strings.Repeat("b", 64)
	ev.Data["session_snapshot"] = map[string]any{"context": "late"}
	if err := s.CheckpointTemporary(ctx, first.CallPermit, ev); !errors.Is(err, domain.ErrCallCheckpoint) {
		t.Fatal("conflicting checkpoint", err)
	}
	if err := s.FinishCall(ctx, first.CallPermit, domain.CallTerminal{Key: "native:2", Status: "succeeded", Output: "ok"}); err != nil {
		t.Fatal(err)
	}
	next := claim(first.ID)
	if err := s.CheckpointTemporary(ctx, first.CallPermit, ev); err != nil {
		t.Fatal(err)
	}
	restored := open(next)
	if restored.Snapshot["context"] != "saved" || restored.Workspace != session.Workspace || restored.Participant != session.Participant || allocator.allocated != 1 {
		t.Fatal("wrong session")
	}
	fresh := open(claim(""))
	if fresh.Workspace == session.Workspace || fresh.Snapshot != nil || allocator.allocated != 2 {
		t.Fatal("leaked history")
	}
	var count int
	if err := s.Pool.QueryRow(ctx, "SELECT count(*) FROM messages WHERE id=$1", first.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal("created app message")
	}
}
