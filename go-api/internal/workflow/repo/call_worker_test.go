package repo_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type childBackend struct {
	key, run                  string
	creates, lookups, cancels atomic.Int32
	lose, missing             bool
	prepare                   func() error
	save                      func(domain.AgentEvent) error
	page                      func(after string) (domain.AgentEventPage, error)
}

func (b *childBackend) DecideCall(context.Context, domain.CallWork) domain.CallDecision {
	return dispatchDecision()
}
func (b *childBackend) PrepareCall(context.Context, domain.CallWork) (domain.AgentRunRequest, error) {
	if b.prepare != nil {
		return domain.AgentRunRequest{}, b.prepare()
	}
	return domain.AgentRunRequest{}, nil
}
func (b *childBackend) CheckpointCall(_ context.Context, _ domain.CallWork, e domain.AgentEvent) error {
	if b.save != nil {
		return b.save(e)
	}
	return nil
}
func (b *childBackend) Create(_ context.Context, req domain.AgentRunRequest) (domain.AgentRun, error) {
	b.creates.Add(1)
	if req.Key != b.key {
		return domain.AgentRun{}, errors.New("wrong key")
	}
	if b.lose {
		return domain.AgentRun{}, domain.ErrAgentInterrupted
	}
	return domain.AgentRun{ID: b.run, Status: "running"}, nil
}
func (b *childBackend) FindAdmission(_ context.Context, key string) (string, error) {
	b.lookups.Add(1)
	if key != b.key || b.missing {
		return "", nil
	}
	return b.run, nil
}
func (b *childBackend) Cancel(_ context.Context, run, reason string) error {
	if run != b.run || reason != "parent_stop_requested" {
		return domain.ErrAgentRequest
	}
	b.cancels.Add(1)
	return nil
}
func (b *childBackend) CallEvents(_ context.Context, run, cursor string) (domain.AgentEventPage, error) {
	if run != b.run {
		return domain.AgentEventPage{}, domain.ErrAgentRunMismatch
	}
	if b.page == nil {
		return domain.AgentEventPage{Next: cursor}, nil
	}
	return b.page(cursor)
}

func (b *childBackend) turn(t *testing.T, s repo.Runs, w domain.CallWork) {
	t.Helper()
	// Recreate the process-local worker on every wakeup.
	worker := usecase.CallWorker{Queue: s, Runtime: b, Backend: b, Lease: time.Minute, Retry: time.Second}
	if err := worker.RunOnce(t.Context(), w.ID); err != nil {
		t.Fatal(err)
	}
}
func wakeCall(t *testing.T, s repo.Runs, w domain.CallWork) {
	pgtest.Exec(t, s.Pool, `UPDATE go_agent_call_jobs SET due_at=now() WHERE call_id=$1`, w.ID)
}

func TestAgentCallWorkerLostCreate(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	w := queuedCall(t, s, p, tgt)
	b := &childBackend{key: w.AdmissionKey(), run: uuid.NewString(), lose: true, missing: true}
	b.turn(t, s, w)
	b.turn(t, s, w)
	ctx := t.Context()
	query := func() (domain.CallRecord, domain.CallPage) {
		t.Helper()
		v, page, err := s.QueryCall(ctx, p, w.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		return v, page
	}
	if v, _ := query(); v.Status != "outcome_unknown" || v.Execution != "" || b.lookups.Load() != 1 {
		t.Fatal(v, b.lookups.Load())
	}
	b.missing = false
	b.page = func(after string) (domain.AgentEventPage, error) {
		switch after {
		case "0-0":
			return domain.AgentEventPage{Events: []domain.AgentEvent{
				{Run: b.run, Type: "run_started", ID: "1-0"},
				{Run: b.run, Type: "pydantic_ai_event", ID: "2-0", Delta: "第一"},
				{Run: b.run, Type: "pydantic_ai_event", ID: "2-1", Delta: "轮"},
			}, Next: "2-1"}, nil
		case "2-1":
			return domain.AgentEventPage{Events: []domain.AgentEvent{
				{Run: b.run, Type: "pydantic_ai_event", ID: "3-0", Delta: "完成"},
				{Run: b.run, Type: "run_succeeded", ID: "4-0", Data: map[string]any{"output": "OK"}},
			}, Next: "4-0"}, nil
		}
		t.Error("lost cursor", after)
		return domain.AgentEventPage{}, domain.ErrAgentStream
	}
	wakeCall(t, s, w)
	b.turn(t, s, w)
	if v, page := query(); v.Status != "running" || v.Execution != b.run || len(page.Items) != 1 || b.lookups.Load() != 2 {
		t.Fatal(v, page, b.lookups.Load())
	}
	saves := 0
	b.save = func(e domain.AgentEvent) error {
		saves++
		if e.ID != "4-0" {
			t.Fatal(e)
		}
		if saves == 1 {
			return errors.New("injected checkpoint outage")
		}
		return nil
	}
	wakeCall(t, s, w)
	b.turn(t, s, w)
	if v, page := query(); v.Status != "running" || !v.Terminal.IsZero() || len(page.Items) != 2 {
		t.Fatal(v, page)
	}
	wakeCall(t, s, w)
	b.turn(t, s, w)
	b.turn(t, s, w)
	if v, page := query(); v.Status != "succeeded" || string(v.Output) != `"OK"` || len(page.Items) != 2 || saves != 2 || b.creates.Load() != 1 {
		t.Fatal(v, page, saves, b.creates.Load())
	}
}

func TestAgentCallWorkerStop(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	ctx := t.Context()
	w := queuedCall(t, s, p, tgt)
	b := &childBackend{key: w.AdmissionKey(), run: uuid.NewString()}
	b.prepare = func() error { return s.StopCall(ctx, p, w.ID, "stop_requested") }
	b.turn(t, s, w)
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Status != "not_executed" || b.creates.Load() != 0 {
		t.Fatal(v, err)
	}
	w = queuedCall(t, s, p, tgt)
	b.key, b.prepare = w.AdmissionKey(), nil
	b.turn(t, s, w)
	if err := s.StopCall(ctx, p, w.ID, "stop_requested"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		wakeCall(t, s, w)
		b.turn(t, s, w)
	}
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Status != "running" || !v.StopConfirmed.IsZero() || v.CancelDispatched.IsZero() || b.cancels.Load() != 1 {
		t.Fatal(v, err, b.cancels.Load())
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET stop_requested_at=now()-interval '1 minute' WHERE id=$1`, w.ID)
	wakeCall(t, s, w)
	b.turn(t, s, w)
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Status != "stop_unconfirmed" || v.Reason != "native_terminal_unconfirmed" {
		t.Fatal(v, err)
	}
	b.page = func(string) (domain.AgentEventPage, error) {
		return domain.AgentEventPage{Events: []domain.AgentEvent{{ID: "5-0", Type: "run_cancelled", Run: b.run}}}, nil
	}
	wakeCall(t, s, w)
	b.turn(t, s, w)
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Status != "stopped" || v.StopConfirmed.IsZero() || v.StopSource != "native_run_event" || b.cancels.Load() != 1 {
		t.Fatal(v, err)
	}
}

func TestAgentCallWorkerMismatch(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	w := queuedCall(t, s, p, tgt)
	b := &childBackend{key: w.AdmissionKey(), run: uuid.NewString()}
	b.page = func(string) (domain.AgentEventPage, error) {
		return domain.AgentEventPage{Events: []domain.AgentEvent{
			{Run: b.run, ID: "1", Type: "pydantic_ai_event", Delta: "untrusted"},
			{Run: uuid.NewString(), ID: "2", Type: "run_succeeded", Data: map[string]any{"output": "wrong"}},
		}}, nil
	}
	b.turn(t, s, w)
	if v, page, err := s.QueryCall(t.Context(), p, w.ID, 0); err != nil || v.Status != "outcome_unknown" || v.Reason != "native_execution_mismatch" || len(page.Items) > 0 || v.Output != nil {
		t.Fatal(v, page, err)
	}
}
