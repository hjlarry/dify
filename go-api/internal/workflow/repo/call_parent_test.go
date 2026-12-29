package repo_test

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func testCallParent(t *testing.T, s repo.Runs) domain.CallParent {
	t.Helper()
	e := execution(t, s)
	if err := s.Schedule(t.Context(), e, 0); err != nil {
		t.Fatal(err)
	}
	session := domain.AgentSession{Agent: uuid.NewString(), SnapshotID: uuid.NewString(), Scope: domain.AgentScope{Owner: e.Owner, Node: "agent", Execution: uuid.NewString()}}
	p, err := domain.NewCallParent(session, domain.AgentSoul{Temporary: true}, e.Origin, 0, []string{uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.RegisterCallParent(t.Context(), p, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAgentCallParentBinding(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	p := testCallParent(t, s)
	var wg sync.WaitGroup
	success := make(chan string, 8)
	for range 8 {
		wg.Go(func() {
			native := uuid.NewString()
			claim, err := s.BindCallRun(ctx, p.ID, native)
			if err == nil && claim.Native == native && claim.ID == p.ID {
				success <- native
				return
			}
			if !errors.Is(err, domain.ErrCallUnavailable) {
				t.Errorf("unexpected bind %v", err)
			}
		})
	}
	wg.Wait()
	if len(success) != 1 {
		t.Fatal("winners", len(success))
	}
	native := <-success
	claimed, err := s.BindCallRun(ctx, p.ID, strings.ReplaceAll(native, "-", ""))
	if err != nil || claimed.Native != native {
		t.Fatal("replay", err)
	}
	replay, err := s.RegisterCallParent(ctx, p, 3*time.Hour)
	if err != nil || replay.Native != native || !p.Deadline.Equal(replay.Deadline) {
		t.Fatal("deadline extension", err)
	}
	next := p
	next.ID, next.Execution = uuid.NewString(), uuid.NewString()
	if _, err = s.RegisterCallParent(ctx, next, time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err = s.BindCallRun(ctx, next.ID, native); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatal("duplicate native run", err)
	}
	for _, mutate := range []func(*domain.CallParent){
		func(q *domain.CallParent) { q.Config.Uploads = nil },
		func(q *domain.CallParent) { q.Config.Snapshot = uuid.NewString() },
		func(q *domain.CallParent) { q.Agent = uuid.NewString() },
		func(q *domain.CallParent) { q.User = uuid.NewString() },
		func(q *domain.CallParent) { q.Execution = uuid.NewString() },
	} {
		changed := p
		mutate(&changed)
		if _, err = s.RegisterCallParent(ctx, changed, time.Hour); !errors.Is(err, domain.ErrCallUnavailable) {
			t.Fatal("authority substitution", err)
		}
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_parent_runs SET closed_at=now() WHERE id=$1`, p.ID)
	if _, err = s.RegisterCallParent(ctx, p, time.Hour); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatal("reopened parent", err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE workflow_runs SET agent_calls_closed_at=now() WHERE id=$1`, p.WorkflowRun)
	next.ID = uuid.NewString()
	if _, err = s.RegisterCallParent(ctx, next, time.Hour); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatal("closed workflow", err)
	}
}

func TestAgentCallOriginalPlan(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	initial := testCallParent(t, s)
	for _, app := range []bool{true, false} {
		source := initial
		if app {
			source.Surface, source.Conversation, source.WorkflowRun, source.Execution = "agent_app", uuid.NewString(), "", ""
		}
		register := func(p domain.CallParent, name string) domain.CallParent {
			t.Helper()
			p.ID = uuid.NewString()
			if app {
				p.Root = p.ID
			}
			p.Config.Capture = &domain.TemporaryPlan{Kind: "snapshot", Snapshot: p.Config.Snapshot, Data: map[string]any{"sealed": name}}
			got, err := s.RegisterCallParent(ctx, p, time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			return got
		}
		source = register(source, "original")
		if err := s.CloseCallParent(ctx, source); err != nil {
			t.Fatal(err)
		}
		next := register(source, "next")
		old, err := s.OriginalCallPlan(ctx, next, source.ID)
		if err != nil || old.Data["sealed"] != "original" {
			t.Fatal("lost original plan", err)
		}
		if app {
			next.Conversation = uuid.NewString()
		} else {
			next.Execution = uuid.NewString()
		}
		other := register(next, "other")
		if _, err = s.OriginalCallPlan(ctx, other, source.ID); !errors.Is(err, domain.ErrCallCapture) {
			t.Fatal("wrong continuation", err)
		}
		other.User = uuid.NewString()
		if _, err = s.OriginalCallPlan(ctx, other, other.ID); !errors.Is(err, domain.ErrCallCapture) {
			t.Fatal("wrong actor", err)
		}
	}
}
