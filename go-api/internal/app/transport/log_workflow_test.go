package transport_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLogExportWorkflow(t *testing.T) {
	f := setup(t)
	app, _, path := exportFixture(t, f, "workflow")
	sc := domain.Scope{Tenant: f.tenant, App: app, Account: f.account}
	const date = "2026-01-01 18:00:00"
	user, workflow := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO end_users(id,tenant_id,app_id,type,session_id)VALUES($1,$2,$3,'api','AbC-Visitor')`, user, f.tenant, app)
	pgtest.Exec(t, f.db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,inputs,outputs,created_at)
 SELECT md5(n::text)::uuid,$1,$2,$3,'workflow',CASE WHEN n=2 THEN 'schedule' ELSE 'app-run' END,'v1',CASE WHEN n=1 THEN 'failed' ELSE 'succeeded' END,'end_user',$4,
 '{"sys.name":1,"arg":"100%"}','{"result":"ok"}',$5::timestamp FROM generate_series(1,203) n`, sc.Tenant, app, workflow, user, date)
	// Every run has two logs. Its second log can appear several pages after the first.
	pgtest.Exec(t, f.db, `INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by,created_at)
 SELECT r.tenant_id,r.app_id,r.workflow_id,r.id,'service-api',CASE WHEN n=1 THEN 'end_user' ELSE 'account' END,CASE WHEN n=1 THEN r.created_by ELSE $2::uuid END,r.created_at+(n-1)*interval '1 second'
 FROM workflow_runs r CROSS JOIN generate_series(1,2) n WHERE app_id=$1`, app, sc.Account)
	var failed string
	if err := f.db.QueryRow(t.Context(), `SELECT id::text FROM workflow_runs WHERE app_id=$1 AND status='failed'`, app).Scan(&failed); err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]int{"": 203, "?status=failed": 1, "?keyword=" + failed: 1, "?keyword=abc-vis": 203, "?keyword=100%25": 203, "?keyword=1_0": 0, "?account_ids=" + f.account: 203, "?end_user_ids=" + uuid.NewString(): 0, "?end_user_ids=" + user + "&account_ids=" + f.account: 203, "?created_at__after=2026-01-01T18:00:01Z&end_user_ids=" + user: 0, "?created_at__before=2026-01-01T18:00:00Z": 203} {
		if got := f.call("GET", path+"/preview"+query, "", 200); got["row_count"] != float64(want) || len(got) != 1 {
			t.Fatal(query, want, got)
		}
	}
	f.call("GET", path+"/preview?estimated_rows=1", "", 422)
	for _, accounts := range [][]string{nil, {f.account}} {
		seen := map[string]bool{}
		var scheduled int
		counts, err := f.store.WorkflowExport(t.Context(), sc, domain.ExportFilters{Accounts: accounts}, func(row domain.LogRow) error {
			if seen[row.Run] || row.Created.Before(time.Date(2026, 1, 1, 18, 0, 0, 0, time.UTC)) || !strings.Contains(row.Input, "100%") || row.Response != `{"result":"ok"}` {
				t.Fatal(row)
			}
			if len(accounts) == 0 && (row.User != "AbC-Visitor" || row.Account != "" || row.Created.Second() != 0) {
				t.Fatal(row)
			}
			if len(accounts) > 0 && (row.Account != f.account || row.AccountName == "" || row.User != "" || row.Created.Second() != 1) {
				t.Fatal(row)
			}
			if row.Source == "schedule" {
				scheduled++
			} else if row.Source != "service-api" {
				t.Fatal(row)
			}
			seen[row.Run] = true
			return nil
		})
		if err != nil || len(seen) != 203 || counts.Rows != 203 || scheduled != 1 {
			t.Fatal(counts, err, len(seen), scheduled)
		}
	}
	calls := 0
	_, err := f.store.WorkflowExport(t.Context(), sc, domain.ExportFilters{}, func(domain.LogRow) error { calls++; return context.Canceled })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(err, calls)
	}
	// A slow count must not prevent the user from submitting the export.
	tx, err := f.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if _, err = tx.Exec(t.Context(), "LOCK TABLE workflow_app_logs IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	preview := f.call("GET", path+"/preview", "", 200)
	if rows, ok := preview["row_count"]; !ok || rows != nil {
		t.Fatal(preview)
	}
	if err = tx.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	sc.Tenant = uuid.NewString()
	if c, err := f.store.WorkflowExport(t.Context(), sc, domain.ExportFilters{}, nil); err != nil || c.Rows != 0 {
		t.Fatal(c, err)
	}
}
