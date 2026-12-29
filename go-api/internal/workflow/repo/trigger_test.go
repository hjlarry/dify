package repo_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type triggerCharges struct {
	charges
	denyWorkflow bool
}

func (c *triggerCharges) Reserve(ctx context.Context, q commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	result, err := c.charges.Reserve(ctx, q)
	if q.Resource == commercial.Workflow && c.denyWorkflow {
		result.Allowed = false
	}
	return result, err
}

func TestTriggerWorkflowAdmission(t *testing.T) {
	ctx := t.Context()
	s := repo.Runs{Pool: pgtest.Open(t)}
	e := execution(t, s)
	e.Origin, e.Entry, e.Trigger, e.TriggerLog = "trigger", "h", "webhook", uuid.NewString()
	o := e.Owner
	pgtest.Exec(t, s.Pool, `INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at)
  VALUES ($1,$2,'h','trigger-webhook','received','enabled',now())`, o.Tenant, o.App)
	pgtest.Exec(t, s.Pool, `INSERT INTO workflow_trigger_logs(id,tenant_id,app_id,workflow_id,root_node_id,trigger_metadata,trigger_type,trigger_data,inputs,status,queue_name,retry_count,created_by_role,created_by,celery_task_id)
 VALUES ($1,$2,$3,$4,'h','{}','trigger-webhook','{}','{}','pending','go-trigger',0,'end_user',$5,$6)`, e.TriggerLog, o.Tenant, o.App, o.Workflow, o.User, e.Task)
	state := func(want string) {
		t.Helper()
		var got string
		if err := s.Pool.QueryRow(ctx, "SELECT status FROM workflow_trigger_logs WHERE id=$1", e.TriggerLog).Scan(&got); err != nil || got != want {
			t.Fatalf("state %q want %q: %v", got, want, err)
		}
	}
	if err := s.Schedule(ctx, e, 1); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal("ordinary service actor accepted", err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE end_users SET type='trigger' WHERE id=$1", o.User)
	bill := &triggerCharges{charges: charges{denied: true, debits: map[string]int64{}}}
	admission := usecase.Admission{Store: s, Cloud: true, SaaS: bill}
	if err := admission.Schedule(ctx, e); !errors.Is(err, usecase.ErrTriggerQuota) || len(bill.reserved) != 1 {
		t.Fatal(err, bill)
	}
	bill.denied, bill.denyWorkflow = false, true
	if err := admission.Schedule(ctx, e); !errors.Is(err, commercial.ErrQuotaExceeded) || errors.Is(err, usecase.ErrTriggerQuota) || len(bill.released) != 1 || bill.released[0].Resource != commercial.Trigger {
		t.Fatal(err, bill)
	}
	bill.denyWorkflow = false
	stale := e
	stale.Task = uuid.NewString()
	stale.Owner.Run = uuid.NewString()
	if err := admission.Schedule(ctx, stale); !errors.Is(err, domain.ErrRunConflict) || len(bill.released) != 3 {
		t.Fatal(err, bill)
	}
	state("pending")
	// Trigger usage succeeded remotely but the receipt was lost. Both
	// reservations are durable, so the worker can confirm the original pair.
	bill.lose = true
	if err := admission.Schedule(ctx, e); err != nil {
		t.Fatal(err)
	}
	state("queued")
	if _, ok, err := s.Claim(ctx, o.Run, time.Minute); err != nil || ok {
		t.Fatal("started without confirmation", ok, err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE go_workflow_jobs SET available_at=now()-interval '1 second' WHERE run_id=$1", o.Run)
	j, ok, err := s.Claim(ctx, o.Run, time.Minute)
	if err != nil || !ok || j.Admitted {
		t.Fatal(err, ok)
	}
	state("running")
	if err := admission.Confirm(ctx, j); err != nil {
		t.Fatal(err)
	}
	if len(bill.debits) != 2 || bill.debits["reservation-"+o.Run] != 1 || bill.debits["reservation-"+e.Task] != 1 || len(bill.reports) != 3 || bill.reports[0].ReservationID != bill.reports[1].ReservationID {
		t.Fatal(bill)
	}
	if err := s.Finish(ctx, j, endOf(j, "succeeded")); err != nil {
		t.Fatal(err)
	}
	state("succeeded")
	var output string
	if err := s.Pool.QueryRow(ctx, `SELECT outputs FROM workflow_trigger_logs WHERE id=$1 AND workflow_run_id=$2 AND finished_at IS NOT NULL AND total_tokens=53`, e.TriggerLog, o.Run).Scan(&output); err != nil || output != `{"answer":"hello"}` {
		t.Fatal(output, err)
	}
	e.Owner.Run = uuid.NewString()
	if err := s.Schedule(ctx, e, 1); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal("second admission", err)
	}
}
