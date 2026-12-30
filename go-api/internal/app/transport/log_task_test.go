package transport_test

import (
	"context"
	"strings"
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

func TestLogExportCreate(t *testing.T) {
	f := setup(t)
	pgtest.Exec(t, f.db, `UPDATE accounts SET timezone='Asia/Shanghai' WHERE id=$1`, f.account)
	for _, kind := range []string{"workflow", "agent", "conversation"} {
		app, _, path := exportFixture(t, f, kind)
		invalid := 422
		if kind == "agent" {
			invalid = 400
		}
		for _, bad := range []string{`null`, `{} {}`, `{"unrelated":true}`, `{"estimated_rows":-1}`, `{"estimated_rows":1.0}`, `{"estimated_rows":true}`, `{"account_ids":null}`, `{"end_user_ids":["bad"]}`, `{"identity_labels":[{}]}`, `{"identity_labels":[{"id":"` + f.account + `","source":"account","label":"x","other":1}]}`, `{"account_ids":[` + strings.Repeat(`"`+f.account+`",`, 100) + `"` + f.account + `"]}`} {
			f.call("POST", path, bad, invalid)
		}
		body := `{"account_ids":["` + f.account + `"],"estimated_rows":0,"identity_labels":[{"id":"` + f.account + `","source":"account","label":"A"},{"id":"` + f.account + `","source":"end-user","label":"ignored"}],`
		switch kind {
		case "workflow":
			f.call("POST", path, `{"status":"success"}`, 422)
			f.call("POST", path, `{"created_at__before":"bad"}`, 422)
			f.call("POST", path, `{"created_at__before":"2020-02-02","created_at__after":"2020-02-03"}`, 400)
			body += `"status":"partial-succeeded","created_at__after":"2024-01-01T08:20:00+08:00","created_at__before":1704069000000}`
		case "conversation":
			f.call("POST", path, `{"sort_by":"id"}`, 422)
			f.call("POST", path, `{"annotation_status":"pending"}`, 422)
			f.call("POST", path, `{"start":"2024-01-01 08:21","end":"2024-01-01 08:20"}`, 400)
			body += `"start":"2024-01-01 08:20","end":"2024-01-01 08:30"}`
		case "agent":
			for _, raw := range []string{"webapp:bad", "caller:forged", "workflow:" + app + ":oops", "unknown"} {
				f.call("POST", path, `{"sources":["`+raw+`"]}`, 400)
			}
			body += `"start":"2024-01-01 08:20","end":"2024-01-01 08:30","sources":[" "," WebApp:` + strings.ToUpper(app) + ` "]}`
		}
		created := f.call("POST", path, body, 202)
		if len(created) != 3 || created["status"] != "pending" || created["estimated_rows"] != float64(0) {
			t.Fatal(created)
		}
		id := created["task_id"].(string)
		if v := f.call("POST", path, body, 429); v["code"] != "log_export_limit_reached" {
			t.Fatal(v)
		}
		latest := f.call("GET", path+"/latest", "", 200)["task"].(map[string]any)
		if latest["task_id"] != id || len(latest["identity_labels"].([]any)) != 1 {
			t.Fatal(latest)
		}
		filters := latest["filters"].(map[string]any)
		const start = "2024-01-01T00:20:00Z"
		const end = "2024-01-01T00:30:00Z"
		switch kind {
		case "workflow":
			if filters["created_at__after"] != start || filters["created_at__before"] != end || filters["status"] != "partial-succeeded" {
				t.Fatal(filters)
			}
		case "conversation":
			if filters["start"] != start || filters["end"] != "2024-01-01T00:30:59.999999Z" || filters["annotation_status"] != "all" || filters["sort_by"] != "-updated_at" {
				t.Fatal(filters)
			}
		case "agent":
			if filters["start"] != start || filters["end"] != end || filters["sources"].([]any)[0] != "webapp:"+app {
				t.Fatal(filters)
			}
		}
		f.call("POST", path+"/"+id+"/cancel", "", 200)
	}
}

type exportMailSink struct{}

func (exportMailSink) Send(context.Context, string, string, string, string) error { return nil }

func TestLogExportMailPrivacy(t *testing.T) {
	f := setup(t)
	for _, kind := range []string{"workflow", "conversation", "agent"} {
		_, target, path := exportFixture(t, f, kind)
		f.auth.Mail = nil
		created := f.call("POST", path, "{}", 202)
		status := path + "/" + created["task_id"].(string)
		if d := f.call("GET", status, "", 200); len(d) != 4 || d["status"] != "pending" {
			t.Fatal(d)
		}
		f.call("PUT", status, `{"enabled":true}`, 403)
		f.auth.Mail = exportMailSink{}
		f.auth.Config.ConsoleWebURL = "https://example.org"
		other := domain.NewExportTask(domain.Scope{Tenant: f.tenant, Account: uuid.NewString()}, kind, target, domain.ExportFilters{}, nil, nil, time.Now())
		if err := f.store.SaveExport(t.Context(), other, ""); err != nil {
			t.Fatal(err)
		}
		if d := f.call("GET", path+"/"+other.ID, "", 200); len(d) != 4 || d["email_notification"] != nil {
			t.Fatal(d)
		}
		f.call("PUT", path+"/"+other.ID, `{"enabled":true}`, 404)
		f.call("POST", path+"/"+other.ID+"/cancel", "", 404)
		f.call("PUT", status, `{}`, 422)
		f.call("PUT", status, `{"enabled":"yes"}`, 422)
		for _, state := range []string{"off", "waiting", "off", "waiting"} {
			body := `{"enabled":true}`
			if state == "off" {
				body = `{"enabled":false}`
			}
			if d := f.call("PUT", status, body, 200); d["email_notification"] != state || len(d) != 1 {
				t.Fatal(d)
			}
			if d := f.call("GET", status, "", 200); d["email_notification"] != state || len(d) != 5 {
				t.Fatal(d)
			}
		}
		f.call("POST", status+"/cancel", "", 200)
		if d := f.call("GET", status, "", 200); d["status"] != "canceled" || len(d) != 4 {
			t.Fatal(d)
		}
		if d := f.call("PUT", status, `{"enabled":true}`, 200); d["email_notification"] != "off" {
			t.Fatal(d)
		}
	}
}
