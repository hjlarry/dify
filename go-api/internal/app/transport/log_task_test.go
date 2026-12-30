package transport_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func exportFixture(t *testing.T, f *fixture, kind string) (string, string, string) {
	t.Helper()
	app, mode := uuid.NewString(), kind
	if kind == "conversation" {
		mode = "chat"
	}
	pgtest.Exec(t, f.db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'App',$3,true,true)`, app, f.tenant, mode)
	if kind != "agent" {
		return app, app, "/apps/" + app + "/" + kind + "-log-exports"
	}
	target := uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id) VALUES ($1,$2,'Export','','','roster','agent_app',$3)`, target, f.tenant, app)
	return app, target, "/agent/" + target + "/log-exports"
}

func TestLogExportLifecycle(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	sc := domain.Scope{Account: f.account, Tenant: f.tenant}
	for _, kind := range []string{"workflow", "agent", "conversation"} {
		_, target, path := exportFixture(t, f, kind)
		latest := func() any { return f.call("GET", path+"/latest", "", 200)["task"] }
		if latest() != nil {
			t.Fatal(kind)
		}
		estimate := int64(16)
		work := domain.NewExportTask(sc, kind, target, domain.ExportFilters{Accounts: []string{sc.Account}}, []domain.ExportLabel{{ID: sc.Account, Source: "account", Label: "Author"}}, &estimate, time.Now())
		if err := f.store.SaveExport(ctx, work, ""); err != nil {
			t.Fatal(err)
		}
		d := latest().(map[string]any)
		if d["task_id"] != work.ID || d["status"] != "pending" || d["estimated_rows"] != float64(16) || len(d) != 7 || len(d["identity_labels"].([]any)) != 1 {
			t.Fatal(d)
		}
		cancel := func(id string, code int) map[string]any { return f.call("POST", path+"/"+id+"/cancel", "", code) }
		cancel(uuid.NewString(), 404)
		claim, err := f.store.ClaimExport(ctx, sc.Tenant)
		if err != nil || claim.ID != work.ID {
			t.Fatal(claim, err)
		}
		if v := cancel(work.ID, 409); v["code"] != "log_export_task_not_cancelable" {
			t.Fatal(v)
		}
		if _, err = f.store.FinishExport(ctx, claim, false); err != nil {
			t.Fatal(err)
		}
		retry := logPath + "/" + kind + "/" + target + "/" + work.ID
		f.call("POST", retry, "", 400)
		f.call("POST", retry+"?workspace_id="+sc.Tenant+"&account_id="+uuid.NewString(), "", 403)
		retry += "?workspace_id=" + sc.Tenant + "&account_id=" + sc.Account
		r := f.call("POST", retry, "", 202)
		id := r["task_id"].(string)
		if len(r) != 4 || id == work.ID || r["status"] != "pending" || r["estimated_rows"] != float64(16) || latest().(map[string]any)["task_id"] != id {
			t.Fatal(r)
		}
		if r = f.call("POST", retry, "", 202); r["task_id"] != id {
			t.Fatal(r)
		}
		for range 2 {
			if v := cancel(id, 200); v["status"] != "canceled" || len(v) != 4 {
				t.Fatal(v)
			}
		}
		if v := f.call("POST", logPath+"/"+kind+"/"+target+"/"+id+"?workspace_id="+sc.Tenant+"&account_id="+sc.Account, "", 404); v["code"] != "log_export_result_not_found" {
			t.Fatal(v)
		}
	}
}
