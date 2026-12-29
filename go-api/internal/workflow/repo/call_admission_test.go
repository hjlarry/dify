package repo_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func callableParent(t *testing.T, s repo.Runs) (domain.CallParent, domain.CallTarget) {
	t.Helper()
	p := testCallParent(t, s)
	target := domain.CallTarget{Kind: "dify", ID: uuid.NewString()}
	p.Config.Targets = []domain.CallTarget{target}
	pgtest.Exec(t, s.Pool, `INSERT INTO tenants(id,name) VALUES($1,'workspace')`, p.Tenant)
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_parent_runs SET config=$2 WHERE id=$1`, p.ID, p.Config)
	p, err := s.BindCallRun(t.Context(), p.ID, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	return p, target
}

func admitRequest(t *testing.T, key string, target domain.CallTarget, previous string) domain.CallAdmission {
	t.Helper()
	a, err := (domain.CallRequest{Key: key, Target: target, Previous: previous, Input: map[string]any{"task": "请查", "password": "private"}}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestAgentCallAdmission(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	a := admitRequest(t, "request", target, "")
	send := func(a domain.CallAdmission, pin string) (domain.CallReceipt, error) {
		return s.AdmitCall(ctx, p, a, pin, time.Minute)
	}
	var wg sync.WaitGroup
	accepted := make(chan domain.CallReceipt, 8)
	for range 8 {
		wg.Go(func() {
			r, err := send(a, uuid.NewString())
			if err != nil {
				t.Error(err)
				return
			}
			accepted <- r
		})
	}
	wg.Wait()
	close(accepted)
	if len(accepted) != 8 {
		t.Fatal("admission lost")
	}
	first := <-accepted
	for r := range accepted {
		if r != first {
			t.Fatal("duplicate dispatch")
		}
	}
	var valid bool
	err := s.Pool.QueryRow(ctx, `SELECT c.status='queued' AND c.snapshot_id IS NULL AND x.snapshot_id IS NULL
        AND x.active_call_id=c.id AND x.generation=1 AND c.context_generation=1 AND c.input_data->>'password'='private'
        AND c.log_input->>'password'='[redacted]' AND c.deadline_at<=c.created_at+interval '61 seconds'
        AND (SELECT count(*) FROM agent_call_contexts)=1 FROM agent_calls c JOIN agent_call_contexts x ON x.id=c.context_id
        WHERE c.id=$1 AND x.id=$2`, first.ID, first.Context).Scan(&valid)
	if err != nil || !valid {
		t.Fatal("invalid claim", err)
	}
	changed, err := (domain.CallRequest{Key: "request", Target: target, Input: "different"}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = send(changed, ""); !errors.Is(err, domain.ErrCallReplay) {
		t.Fatal("replay changed", err)
	}
	next := admitRequest(t, "more", target, first.ID)
	if _, _, err = s.PreflightCall(ctx, p, next); !errors.Is(err, domain.ErrCallUnfinished) {
		t.Fatal(err)
	}
	version := uuid.NewString()
	pgtest.Exec(t, s.Pool, `UPDATE agent_calls SET terminal_at=now(),status='succeeded',snapshot_id=$1,execution_ref='run' WHERE id=$2`, version, first.ID)
	if _, _, err = s.PreflightCall(ctx, p, next); !errors.Is(err, domain.ErrCallPin) {
		t.Fatal(err)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_contexts SET active_call_id=NULL,snapshot_id=$1 WHERE id=$2`, version, first.Context)
	if _, pin, err := s.PreflightCall(ctx, p, next); err != nil || pin != version {
		t.Fatal(pin, err)
	}
	if _, err = send(next, uuid.NewString()); !errors.Is(err, domain.ErrCallPin) {
		t.Fatal("wrong pin", err)
	}
	results := make(chan error, 6)
	for i := range 6 {
		req := admitRequest(t, fmt.Sprint(i), target, first.ID)
		wg.Go(func() {
			got, err := send(req, version)
			if err == nil && (got.ID == first.ID || got.Context != first.Context) {
				t.Error("incorrect continuation")
			}
			results <- err
		})
	}
	wg.Wait()
	close(results)
	n := 0
	for err := range results {
		if err == nil {
			n++
		} else if !errors.Is(err, domain.ErrCallBusy) {
			t.Fatal(err)
		}
	}
	if n != 1 {
		t.Fatal("concurrent claims", n)
	}
	pgtest.Exec(t, s.Pool, `UPDATE agent_call_parent_runs SET output_sealed_at=now() WHERE id=$1`, p.ID)
	if _, err = send(next, version); !errors.Is(err, domain.ErrCallInactive) {
		t.Fatal("sealed", err)
	}
	if r, err := send(a, ""); err != nil || r != first {
		t.Fatal("lost receipt", err)
	}
}

func TestAgentCallAdmissionFences(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	p, target := callableParent(t, s)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	a := admitRequest(t, "admit", target, "")
	send := func() error { _, err := s.AdmitCall(ctx, p, a, "", time.Minute); return err }
	check := func(want error) {
		t.Helper()
		if err := send(); !errors.Is(err, want) {
			t.Fatal(err, want)
		}
	}
	exec(`UPDATE tenants SET status='archive' WHERE id=$1`, p.Tenant)
	check(domain.ErrCallWorkspace)
	exec(`UPDATE tenants SET status='normal' WHERE id=$1`, p.Tenant)
	exec(`UPDATE workflow_runs SET stop_requested_at=now() WHERE id=$1`, p.Root)
	check(domain.ErrCallInactive)
	exec(`UPDATE workflow_runs SET stop_requested_at=NULL WHERE id=$1`, p.Root)
	exec(`ALTER TABLE agent_calls ADD CONSTRAINT inject CHECK(false) NOT VALID`)
	if err := send(); err == nil {
		t.Fatal("expected insertion failure")
	}
	exec(`ALTER TABLE agent_calls DROP CONSTRAINT inject`)
	var count int
	if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM agent_call_contexts`).Scan(&count); err != nil || count != 0 {
		t.Fatal("orphan context", err, count)
	}
	exec(`INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,material_ids,status,created_at,terminal_at)
        SELECT gen_random_uuid(),$1,gen_random_uuid(),$2,'dify',$3,n::text,'fp','[]','succeeded',now(),now() FROM generate_series(1,127) n`, p.Tenant, p.Root, target.ID)
	check(nil)
	check(nil)
	a = admitRequest(t, "new", target, "")
	check(domain.ErrCallLimit)
}
