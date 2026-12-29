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

func queuedCall(t *testing.T, s repo.Runs, p domain.CallParent, target domain.CallTarget) domain.CallWork {
	t.Helper()
	ctx := t.Context()
	receipt, err := s.AdmitCall(ctx, p, admitRequest(t, uuid.NewString(), target, ""), "", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.InspectCall(ctx, receipt.ID)
	if err != nil || w.Record.Status != "queued" || w.Pin() != "" || w.Generation != 1 {
		t.Fatal(w, err)
	}
	return w
}

func dispatchDecision() domain.CallDecision {
	return domain.CallDecision{Snapshot: uuid.NewString(), Slots: 1, Lease: time.Minute, Retry: time.Second}
}

func TestAgentCallCapacity(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	first := queuedCall(t, s, p, tgt)
	second := queuedCall(t, s, p, tgt)
	ctx := t.Context()
	d := dispatchDecision()
	claim := func(w domain.CallWork, want bool) domain.CallWork {
		t.Helper()
		got, err := s.ClaimCall(ctx, w, d)
		if err != nil || got.SubmissionAllowed(time.Now()) != want {
			t.Fatal("claim", got.ID, want, err)
		}
		return got
	}
	claim(second, false)
	var wg sync.WaitGroup
	winners := make(chan domain.CallWork, 8)
	for range 8 {
		wg.Go(func() {
			v, err := s.ClaimCall(ctx, first, d)
			if err != nil {
				t.Error(err)
			}
			if v.Token != "" {
				winners <- v
			}
		})
	}
	wg.Wait()
	if len(winners) != 1 {
		t.Fatal("winners", len(winners))
	}
	active := <-winners
	if v, err := s.ReadDispatch(ctx, active.CallPermit); err != nil || v.Record.Snapshot != d.Snapshot || v.Record.Context != first.Record.Context || !v.SubmissionAllowed(time.Now()) {
		t.Fatal(v, err)
	}
	run := uuid.NewString()
	if err := s.StartCall(ctx, active.CallPermit, run); err != nil {
		t.Fatal(err)
	}
	claim(second, false)
	sub := domain.CallTarget{Kind: "dify", ID: uuid.NewString()}
	parent, err := s.RegisterChildParent(ctx, active.CallPermit, uuid.NewString(), domain.CallConfig{Snapshot: d.Snapshot, Targets: []domain.CallTarget{sub}})
	if err != nil {
		t.Fatal(err)
	}
	parent, err = s.BindCallRun(ctx, parent.ID, run)
	if err != nil {
		t.Fatal(err)
	}
	a := queuedCall(t, s, parent, sub)
	b := queuedCall(t, s, parent, sub)
	claim(b, false)
	borrowed := claim(a, true)
	var lender string
	if err = s.Pool.QueryRow(ctx, `SELECT capacity_parent_call_id::text FROM agent_calls WHERE id=$1`, borrowed.ID).Scan(&lender); err != nil || lender != active.ID {
		t.Fatal(lender, err)
	}
	claim(b, false)
	if err = s.FinishCall(ctx, borrowed.CallPermit, domain.CallTerminal{Key: "native:1", Status: "succeeded", Output: 1}); err != nil {
		t.Fatal(err)
	}
	borrowed = claim(b, true)
	if err = s.RejectCall(ctx, borrowed.CallPermit, "policy_denied"); err != nil {
		t.Fatal(err)
	}
	if err = s.FinishCall(ctx, active.CallPermit, domain.CallTerminal{Key: "native:2", Status: "succeeded", Output: 1}); err != nil {
		t.Fatal(err)
	}
	claim(second, true)
	next, err := s.AdmitCall(ctx, p, admitRequest(t, "more", tgt, active.ID), d.Snapshot, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	w, err := s.InspectCall(ctx, next.ID)
	if err != nil || w.Pin() != d.Snapshot || w.Generation != 2 {
		t.Fatal(w, err)
	}
	d.Snapshot = uuid.NewString()
	claim(w, false)
	if v, _, err := s.QueryCall(ctx, p, next.ID, 0); err != nil || v.Status != "not_executed" || v.Reason != "snapshot_unavailable" {
		t.Fatal(v, err)
	}
}

func TestAgentCallDispatchFences(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	ctx := t.Context()
	p, tgt := callableParent(t, s)
	w := queuedCall(t, s, p, tgt)
	changed := w
	changed.Record.Materials = []string{"extra"}
	d := dispatchDecision()
	if _, err := s.ClaimCall(ctx, changed, d); !errors.Is(err, domain.CallError("queued_call_changed")) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET deadline_at=now()-interval '1 second' WHERE id=$1`, w.ID)
	if v, err := s.InspectCall(ctx, w.ID); err != nil || v.ID != "" {
		t.Fatal(err)
	}
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Status != "not_executed" || v.WaitReason != "deadline_exceeded" {
		t.Fatal(v, err)
	}
	w = queuedCall(t, s, p, tgt)
	d.Denied = domain.ErrTargetForbidden
	if v, err := s.ClaimCall(ctx, w, d); err != nil || v.ID != "" {
		t.Fatal(v, err)
	}
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Reason != string(d.Denied) || v.Execution != "" {
		t.Fatal(v, err)
	}
	d.Denied = ""
	w = queuedCall(t, s, p, tgt)
	pgtest.Exec(t, s.Pool, `UPDATE tenants SET status='archive' WHERE id=$1`, p.Tenant)
	if v, err := s.ClaimCall(ctx, w, d); err != nil || v.ID != "" {
		t.Fatal(v, err)
	}
	if v, _, err := s.QueryCall(ctx, p, w.ID, 0); err != nil || v.Reason != "workspace_unavailable" || v.CanSupplement {
		t.Fatal(v, err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE tenants SET status='normal' WHERE id=$1`, p.Tenant)
	w = queuedCall(t, s, p, tgt)
	active, err := s.ClaimCall(ctx, w, d)
	if err != nil || active.ID == "" {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET dispatch_lease_until=now()-interval '1 second' WHERE id=$1`, active.ID)
	if _, err = s.ReadDispatch(ctx, active.CallPermit); !errors.Is(err, domain.ErrCallInactive) {
		t.Fatal(err)
	}
	if v, err := s.ClaimCall(ctx, w, d); err != nil || v.ID != "" {
		t.Fatal("second permit", err)
	}
	if err = s.StartCall(ctx, active.CallPermit, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err = s.CloseCallParent(ctx, p); err != nil {
		t.Fatal(err)
	}
	if v, err := s.ReadDispatch(ctx, active.CallPermit); err != nil || !v.Inactive || v.Record.StopRequested.IsZero() || v.SubmissionAllowed(time.Now()) {
		t.Fatal(v, err)
	}
}
