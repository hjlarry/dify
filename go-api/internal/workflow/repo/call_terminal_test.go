package repo_test

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestAgentCallTerminal(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	ctx := t.Context()
	c := activeChild(t, s, p, target)
	d := domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	pin := uuid.NewString()
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET snapshot_id=$1 WHERE id=$2`, pin, c.ID)
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_contexts SET snapshot_id=$1 WHERE active_call_id=$2`, pin, c.ID)
	terminal := domain.CallTerminal{Key: "native:2", Status: "succeeded", Output: true}
	forged := d
	forged.Token = uuid.NewString()
	if err := s.FinishCall(ctx, forged, terminal); !errors.Is(err, domain.ErrCallDispatch) {
		t.Fatal(err)
	}
	if err := s.StartCall(ctx, d, uuid.NewString()); !errors.Is(err, domain.ErrExecutionChanged) {
		t.Fatal(err)
	}
	if err := s.RejectCall(ctx, d, "not_allowed"); !errors.Is(err, domain.ErrDispatchStarted) {
		t.Fatal(err)
	}
	if err := s.UncertainCall(ctx, d, "late_response", true); err != nil {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || v.Status != "running" || !v.WaitEnded.IsZero() {
		t.Fatal(v, err)
	}
	if _, err := s.SupplementCall(ctx, p, c.ID, domain.CallPost{Kind: "supplement", Key: "k", Payload: "more"}); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE agent_call_contexts ADD CONSTRAINT hold CHECK(active_call_id IS NOT NULL) NOT VALID`)
	if err := s.FinishCall(ctx, d, terminal); err == nil {
		t.Fatal("expected rollback")
	}
	if v, _, err := s.QueryCall(ctx, p, c.ID, 0); err != nil || v.Status != "running" || !v.Terminal.IsZero() {
		t.Fatal(v, err)
	}
	pgtest.Exec(t, s.Pool, `ALTER TABLE agent_call_contexts DROP CONSTRAINT hold`)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if err := s.FinishCall(ctx, d, terminal); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	v, _, err := s.QueryCall(ctx, p, c.ID, 0)
	if err != nil || v.Status != "failed" || string(v.Output) != "true" || v.Reason != "output_format_invalid" || v.LastState != "succeeded" || v.Terminal.IsZero() || v.CanSupplement {
		t.Fatal(v, err)
	}
	var n int
	if err = s.Pool.QueryRow(ctx, `SELECT terminal_message_sequence FROM agent_calls WHERE id=$1`, c.ID).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	next := admitRequest(t, "again", target, c.ID)
	r, err := s.AdmitCall(ctx, p, next, pin, time.Minute)
	if err != nil || r.Context != v.Context {
		t.Fatal(r, err)
	}
	if err = s.FinishCall(ctx, d, terminal); err != nil {
		t.Fatal(err)
	}
	terminal.Output = 12
	if err = s.FinishCall(ctx, d, terminal); !errors.Is(err, domain.ErrTerminalChanged) {
		t.Fatal(err)
	}
	if v, _, err = s.QueryCall(ctx, p, r.ID, 0); err != nil || !v.CanSupplement || v.Status != "queued" {
		t.Fatal(v, err)
	}
}

func TestAgentCallDispatchEvidence(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	ctx := t.Context()
	pending := func() domain.CallPermit {
		c := activeChild(t, s, p, target)
		pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET status='dispatching',execution_ref=NULL WHERE id=$1`, c.ID)
		return domain.CallPermit{Parent: p, ID: c.ID, Token: c.Token}
	}
	d := pending()
	for range 2 {
		if err := s.RejectCall(ctx, d, "policy_denied"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.StartCall(ctx, d, uuid.NewString()); err == nil {
		t.Fatal("reopened rejected dispatch")
	}
	if err := s.RejectCall(ctx, d, "other"); !errors.Is(err, domain.ErrDispatchStarted) {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, d.ID, 0); err != nil || v.Status != "not_executed" || v.Reason != "policy_denied" || v.Terminal.IsZero() {
		t.Fatal(v, err)
	}
	d = pending()
	if err := s.UncertainCall(ctx, d, "backend_timeout", true); err != nil {
		t.Fatal(err)
	}
	if err := s.RejectCall(ctx, d, "policy_denied"); !errors.Is(err, domain.ErrDispatchStarted) {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, d.ID, 0); err != nil || v.Status != "outcome_unknown" || v.CanSupplement || v.WaitReason != "backend_timeout" || v.WaitEnded.IsZero() {
		t.Fatal(v, err)
	}
	run := uuid.NewString()
	if err := s.StartCall(ctx, d, run); err != nil {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, d.ID, 0); err != nil || v.Status != "running" || v.Execution != run || !v.CanSupplement {
		t.Fatal(v, err)
	}
	if err := s.RecordCallCancellation(ctx, d); err == nil {
		t.Fatal("cancellation without intent")
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET stop_requested_at=now() WHERE id=$1`, d.ID)
	if err := s.RecordCallCancellation(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.UncertainCall(ctx, d, "lost_stop", false); err != nil {
		t.Fatal(err)
	}
	v, _, err := s.QueryCall(ctx, p, d.ID, 0)
	if err != nil || v.WaitReason != "backend_timeout" || v.Status != "stop_unconfirmed" || !v.StopConfirmed.IsZero() || v.CancelDispatched.IsZero() || v.CanSupplement || !v.Terminal.IsZero() {
		t.Fatal(v, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_parent_runs SET closed_at=now() WHERE id=$1`, p.ID)
	if err = s.FinishCall(ctx, d, domain.CallTerminal{Key: "native:3", Status: "stopped", Source: "native_run_event", State: "cancelled", Reason: "native_cancelled"}); err != nil {
		t.Fatal(err)
	}
	if err = s.StartCall(ctx, d, run); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordCallCancellation(ctx, d); err != nil {
		t.Fatal(err)
	}
	got, _, err := s.QueryCall(ctx, p, d.ID, 0)
	if err != nil || got.StopConfirmed.IsZero() || got.Status != "stopped" || got.StopSource != "native_run_event" || got.LastState != "cancelled" || !v.CancelDispatched.Equal(got.CancelDispatched) {
		t.Fatal(got, err)
	}
}
