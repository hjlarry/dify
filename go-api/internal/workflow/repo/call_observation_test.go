package repo_test

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestAgentCallWorkerRecovery(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, tgt := callableParent(t, s)
	ctx := t.Context()
	w := queuedCall(t, s, p, tgt)
	d := dispatchDecision()
	due := func(want bool) {
		t.Helper()
		ids, err := s.DueCalls(ctx, d.Lease)
		if err != nil || slices.Contains(ids, w.ID) != want {
			t.Fatal(ids, err)
		}
	}
	due(true)
	active, err := s.ClaimCall(ctx, w, d)
	if err != nil {
		t.Fatal(err)
	}
	permit := active.CallPermit
	due(false)
	if ok, err := s.ReserveCallLookup(ctx, permit, d.Lease, d.Retry); err != nil || ok {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET dispatch_lease_until=now()-interval '1 second' WHERE id=$1`, w.ID)
	due(true)
	var wg sync.WaitGroup
	hits := make(chan bool, 8)
	for range 8 {
		wg.Go(func() {
			ok, err := s.ReserveCallLookup(ctx, permit, d.Lease, time.Minute)
			if err != nil {
				t.Error(err)
			}
			if ok {
				hits <- true
			}
		})
	}
	wg.Wait()
	if len(hits) != 1 {
		t.Fatal("lookup claims", len(hits))
	}
	due(false)
	if err = s.UncertainCall(ctx, permit, "native_submission_unknown", true); err != nil {
		t.Fatal(err)
	}
	if v, err := s.ClaimCall(ctx, w, d); err != nil || v.Token != "" {
		t.Fatal("dispatched twice", v, err)
	}
	if err = s.StartCall(ctx, permit, tgt.ID); err != nil {
		t.Fatal(err)
	}
	due(true)
	leases := make(chan domain.CallObservation, 8)
	for range 8 {
		wg.Go(func() {
			o, err := s.ObserveCall(ctx, permit)
			if err != nil {
				t.Error(err)
			}
			if o.Observer != "" {
				leases <- o
			}
		})
	}
	wg.Wait()
	if len(leases) != 1 {
		t.Fatal("observer claims", len(leases))
	}
	first := <-leases
	if first.Cursor != "0-0" || first.StopSent {
		t.Fatal(first)
	}
	due(false)
	wake := func() {
		pgtest.Exec(t, s.Pool, `UPDATE go_agent_call_jobs SET due_at=now()-interval '1 second' WHERE call_id=$1`, w.ID)
	}
	wake()
	next, err := s.ObserveCall(ctx, permit)
	if err != nil || next.Observer == first.Observer || next.Cursor != "0-0" {
		t.Fatal(next, err)
	}
	if err = s.AdvanceCall(ctx, first, "1-0", time.Second); !errors.Is(err, domain.ErrCallDispatch) {
		t.Fatal(err)
	}
	if err = s.AdvanceCall(ctx, next, "2-4", time.Minute); err != nil {
		t.Fatal(err)
	}
	due(false)
	wake()
	if err = s.StopCall(ctx, p, w.ID, "stop_requested"); err != nil {
		t.Fatal(err)
	}
	if err = s.RecordCallCancellation(ctx, permit); err != nil {
		t.Fatal(err)
	}
	next, err = s.ObserveCall(ctx, permit)
	if err != nil || next.Cursor != "2-4" || !next.StopSent {
		t.Fatal(next, err)
	}
	if err = s.UncertainCall(ctx, permit, "native_terminal_unconfirmed", false); err != nil {
		t.Fatal(err)
	}
	wake()
	due(true)
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET deadline_at=now()-interval '6 minutes' WHERE id=$1`, w.ID)
	due(false)
	if v, err := s.ObserveCall(ctx, permit); err != nil || v.Observer != "" {
		t.Fatal(v, err)
	}
}

func TestAgentCallWorkerOwnership(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	own := queuedCall(t, s, p, target)
	classic := queuedCall(t, s, p, target)
	pgtest.Exec(t, s.Pool, "DELETE FROM go_agent_call_jobs WHERE call_id=$1", classic.ID)
	pgtest.Exec(t, s.Pool, "UPDATE agent_calls SET next_poll_at=NULL WHERE id=$1", classic.ID)
	check := func() {
		t.Helper()
		// Same eligibility test as the 1.21.1 Celery recovery task.
		var eligible []string
		if err := s.Pool.QueryRow(ctx, `SELECT array(SELECT id::text FROM agent_calls WHERE tenant_id=$1 AND terminal_at IS NULL
          AND (next_poll_at IS NULL OR next_poll_at<=timezone('UTC',now())))`, p.Tenant).Scan(&eligible); err != nil || !slices.Equal(eligible, []string{classic.ID}) {
			t.Fatalf("classic recovery %v: %v", eligible, err)
		}
		ids, err := s.DueCalls(ctx, time.Minute)
		if err != nil || !slices.Equal(ids, []string{own.ID}) {
			t.Fatalf("go recovery %v: %v", ids, err)
		}
	}
	check()
	if _, err := s.InspectCall(ctx, classic.ID); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatalf("inspected classic job: %v", err)
	}
	if _, err := s.ClaimCall(ctx, classic, dispatchDecision()); !errors.Is(err, domain.ErrCallUnavailable) {
		t.Fatalf("claimed classic job: %v", err)
	}
	active, err := s.ClaimCall(ctx, own, dispatchDecision())
	if err != nil {
		t.Fatal(err)
	}
	if err = s.StartCall(ctx, active.CallPermit, target.ID); err != nil {
		t.Fatal(err)
	}
	check()
	if err = s.FinishCall(ctx, active.CallPermit, domain.CallTerminal{Key: "done", Status: "succeeded", Output: "ok"}); err != nil {
		t.Fatal(err)
	}
	var leftover int
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM go_agent_call_jobs WHERE tenant_id=$1", p.Tenant).Scan(&leftover); err != nil || leftover != 0 {
		t.Fatalf("orphan wakeups %d: %v", leftover, err)
	}
}
