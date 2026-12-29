package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type childAllocation struct {
	allocated, discarded int
	hook                 func(context.Context) error
}

func (a *childAllocation) Allocate(ctx context.Context, req domain.AllocateAgentBinding) (domain.AgentAllocation, error) {
	a.allocated++
	if a.hook != nil {
		if err := a.hook(ctx); err != nil {
			return domain.AgentAllocation{}, err
		}
	}
	return domain.AgentAllocation{BindingRef: "resource-" + req.Binding, WorkspaceRef: "volume-" + req.Workspace}, nil
}
func (a *childAllocation) Destroy(_ context.Context, v domain.AgentAllocation, workspace bool) error {
	if !workspace || v.BindingRef == "" || v.WorkspaceRef == "" {
		return domain.ErrAgentBinding
	}
	a.discarded++
	return nil
}

func openTestChild(t *testing.T, s repo.Runs, w domain.CallWork, allocator *childAllocation, authorize func(context.Context) error) (domain.AgentSession, error) {
	t.Helper()
	r, err := s.EnsureCallApp(t.Context(), w.CallPermit)
	if err != nil {
		return domain.AgentSession{}, err
	}
	sessions := usecase.AgentSessions{AgentSessionStore: repo.AgentSessions{Pool: s.Pool, Child: &w.CallPermit}, Allocator: allocator, Reauthorize: authorize}
	return sessions.Open(t.Context(), w.ChildScope(r.App))
}

func TestChildAgentSession(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	w := childDispatch(t, s)
	allocator := &childAllocation{}
	session, err := openTestChild(t, s, w, allocator, nil)
	if err != nil || session.Participant == "" || session.SnapshotID != w.Record.Snapshot || session.Scope.Owner.Conversation != w.Record.Context {
		t.Fatal(session, err)
	}
	var owned bool
	if err = s.Pool.QueryRow(ctx, `SELECT c.name='请查' AND c.from_end_user_id=$2 AND c.from_account_id IS NULL AND
 w.owner_id=c.id AND c.agent_workspace_binding_id=$3 AND c.app_id=$4 FROM conversations c
 JOIN agent_workspace_bindings b ON b.id=c.agent_workspace_binding_id JOIN agent_workspaces w ON w.id=b.workspace_id WHERE c.id=$1`,
		w.Record.Context, w.Parent.User, session.Participant, session.Scope.Owner.App).Scan(&owned); err != nil || !owned {
		t.Fatal(owned, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_workspace_bindings SET session_snapshot='{"schema_version":2,"layers":{"messages":["private history"]}}' WHERE id=$1`, session.Participant)
	if err = s.StartCall(ctx, w.CallPermit, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishCall(ctx, w.CallPermit, domain.CallTerminal{Key: "first", Status: "succeeded"}); err != nil {
		t.Fatal(err)
	}
	next, err := s.AdmitCall(ctx, w.Parent, admitRequest(t, "follow", w.Record.Target, w.ID), w.Record.Snapshot, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.InspectCall(ctx, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := dispatchDecision()
	d.Snapshot = w.Record.Snapshot
	second, err := s.ClaimCall(ctx, v, d)
	if err != nil {
		t.Fatal(err)
	}
	reused, err := openTestChild(t, s, second, allocator, nil)
	if err != nil || session.Participant != reused.Participant || session.BackendRef != reused.BackendRef || reused.Snapshot["layers"] == nil || allocator.allocated != 1 {
		t.Fatal(reused, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE conversations SET from_end_user_id=gen_random_uuid() WHERE id=$1`, next.Context)
	if _, err = openTestChild(t, s, second, allocator, nil); !errors.Is(err, domain.CallError("native_context_unavailable")) {
		t.Fatal(err)
	}
}

func TestChildAgentAllocationFences(t *testing.T) {
	for _, mode := range []string{"stop", "revoke", "stale", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			s := repo.Runs{Pool: pgtest.Open(t)}
			w := childDispatch(t, s)
			allocator := &childAllocation{hook: func(ctx context.Context) error {
				switch mode {
				case "stop":
					bound, cancel := context.WithTimeout(ctx, time.Second)
					defer cancel()
					return s.StopCall(bound, w.Parent, w.ID, "stop_requested")
				case "stale":
					pgtest.Exec(t, s.Pool, `UPDATE agent_call_contexts SET generation=generation+1 WHERE id=$1`, w.Record.Context)
				case "rollback":
					pgtest.Exec(t, s.Pool, `ALTER TABLE agent_workspace_bindings ADD CONSTRAINT inject CHECK(false) NOT VALID`)
				}
				return nil
			}}
			_, err := openTestChild(t, s, w, allocator, func(context.Context) error {
				if mode == "revoke" {
					return domain.ErrTargetForbidden
				}
				return nil
			})
			if err == nil || allocator.allocated != 1 || allocator.discarded != 1 {
				t.Fatal(mode, err, allocator)
			}
			for _, table := range []string{"conversations", "agent_workspaces", "agent_workspace_bindings"} {
				var count int
				if err = s.Pool.QueryRow(t.Context(), "SELECT count(*) FROM "+table).Scan(&count); err != nil || count != 0 {
					t.Fatal(table, count, err)
				}
			}
		})
	}
}
