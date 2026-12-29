package trigger_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/trigger/repo"
	"github.com/langgenius/dify/go-api/internal/trigger/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

const scheduleGraph = `{"nodes":[{"id":"tick","data":{"type":"trigger-schedule","mode":"cron","cron_expression":"*/5 * * * *"}},{"id":"end","data":{"type":"end","outputs":[{"variable":"owner","value_selector":["sys","user_id"]}]}}],"edges":[{"source":"tick","target":"end"}]}`

func TestScheduleSingleDispatch(t *testing.T) {
	ctx := t.Context()
	c, w := workflowtest.Host(t, "http://127.0.0.1:1", "local-test")
	db := c.Storage.PG
	store := repo.Store{Pool: db}
	poller := usecase.Poller{Dispatcher: usecase.Dispatcher{Store: store, Workflows: w}, Enabled: true, Batch: 1}
	now := time.Date(2026, 12, 30, 12, 02, 0, 0, time.UTC)
	seed := func(status, expr string) string {
		app := workflowtest.Request(t, c, scheduleGraph).Target.App
		pgtest.Exec(t, db, `INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at) VALUES ($1,$2,'tick','trigger-schedule','tick',$3,now())`, c.Tenant, app, status)
		pgtest.Exec(t, db, `INSERT INTO workflow_schedule_plans(tenant_id,app_id,node_id,cron_expression,timezone,next_run_at) VALUES ($1,$2,'tick',$3,'UTC',$4)`, c.Tenant, app, expr, now.Add(-time.Hour))
		return app
	}
	disabled := seed("disabled", "* * * * *")
	app := seed("enabled", "*/5 * * * *")
	race := func(at time.Time, want int32) {
		t.Helper()
		var group sync.WaitGroup
		var dispatched atomic.Int32
		for range 8 {
			group.Go(func() {
				count, err := poller.Poll(ctx, at)
				if err != nil {
					t.Error(err)
				}
				dispatched.Add(int32(count))
			})
		}
		group.Wait()
		if dispatched.Load() != want {
			t.Fatalf("dispatched %d, want %d", dispatched.Load(), want)
		}
	}
	race(now, 1)
	race(now, 0)
	var due time.Time
	if err := db.QueryRow(ctx, "SELECT next_run_at FROM workflow_schedule_plans WHERE app_id=$1", app).Scan(&due); err != nil || !due.Equal(now.Add(3*time.Minute)) {
		t.Fatal(due, err)
	}
	check := func(app string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM workflow_trigger_logs WHERE app_id=$1", app).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	check(app, 1)
	check(disabled, 0)
	runOne := func() {
		t.Helper()
		var id string
		if err := db.QueryRow(ctx, `SELECT workflow_run_id::text FROM workflow_trigger_logs WHERE app_id=$1 AND status='queued'`, app).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if ok, err := w.Worker().RunOnce(ctx, id); !ok || err != nil {
			t.Fatal(ok, err)
		}
		var n int
		err := db.QueryRow(ctx, `SELECT count(*) FROM workflow_trigger_logs l JOIN workflow_runs r ON r.id=l.workflow_run_id
   WHERE l.app_id=$1 AND r.id=$2 AND l.trigger_type='trigger-schedule' AND r.triggered_from='schedule'
   AND l.status='succeeded' AND r.total_steps=2 AND r.status='succeeded' AND r.created_by=$3
   AND r.created_by_role='account' AND l.outputs::jsonb->>'owner'=$3::uuid::text`, app, id, c.Account).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal("incomplete trigger run", n, err)
		}
	}
	runOne()

	// Lose the poller between its durable commit and admission. A second
	// poller must recover the same row and reject the previous delivery token.
	lost, err := store.Due(ctx, due, 1)
	if err != nil || len(lost) != 1 {
		t.Fatal(lost, err)
	}
	race(due, 0)
	pgtest.Exec(t, db, "UPDATE workflow_trigger_logs SET triggered_at=now()-interval '5 minutes' WHERE id=$1", lost[0].Log)
	race(due, 1)
	if err = poller.Deliver(ctx, lost[0]); !errors.Is(err, run.ErrRunConflict) {
		t.Fatal("expired delivery admitted", err)
	}
	check(app, 2)
	runOne()

	bad := seed("enabled", "not a valid expression")
	if n, err := poller.Poll(ctx, due); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	check(bad, 1)
	race(due, 0)
	a, b := seed("enabled", "* * * * *"), seed("enabled", "* * * * *")
	poller.Batch, poller.MaxPerTick = 4, 1
	for range 2 {
		if n, err := poller.Poll(ctx, due); n != 1 || err != nil {
			t.Fatal(n, err)
		}
	}
	check(a, 1)
	check(b, 1)
}
