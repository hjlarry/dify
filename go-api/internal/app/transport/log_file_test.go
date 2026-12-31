package transport_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLogExportDownloads(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	const data = "\ufeff\"header\"\r\n\"测试\"\r\n"
	download := func(path string, want int) {
		t.Helper()
		// A fresh browser without a Console session follows a signed URL.
		client := http.Client{Timeout: 5 * time.Second}
		req, err := http.NewRequestWithContext(ctx, "GET", f.base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatal(res.StatusCode, string(b), err)
		}
		if want == 200 && (string(b) != data || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("Content-Type") != domain.LogCSVContentType || res.Header.Get("X-Content-Type-Options") != "nosniff" || res.Header.Get("Referrer-Policy") != "no-referrer" || !strings.HasPrefix(res.Header.Get("Content-Disposition"), "attachment; filename=")) {
			t.Fatal(res.Header, string(b))
		}
	}
	for _, kind := range []string{"workflow", "conversation", "agent"} {
		app, tenant, mode := uuid.NewString(), f.tenant, kind
		if kind == "conversation" {
			mode = "chat"
		}
		if kind == "workflow" {
			tenant = uuid.NewString()
			pgtest.Exec(t, f.db, `INSERT INTO tenants(id,name)VALUES($1,'Alternate')`, tenant)
			pgtest.Exec(t, f.db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role,current)VALUES($1,$2,'admin',false)`, tenant, f.account)
		}
		pgtest.Exec(t, f.db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'App',$3,true,true)`, app, tenant, mode)
		target, path := app, "/apps/"+app+"/"+kind+"-log-exports/"
		if kind == "agent" {
			target = uuid.NewString()
			pgtest.Exec(t, f.db, `INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id) VALUES ($1,$2,'Export','','','roster','agent_app',$3)`, target, tenant, app)
			path = "/agent/" + target + "/log-exports/"
		}
		task := domain.NewExportTask(domain.Scope{Tenant: tenant, Account: f.account}, kind, target, domain.ExportFilters{}, nil, nil, time.Now())
		if err := f.store.SaveExport(ctx, task, ""); err != nil {
			t.Fatal(err)
		}
		issue := path + task.ID + "/download-url"
		if tenant != f.tenant {
			issue += "?workspace_id=" + tenant
		}
		if d := f.call("POST", issue, "", 409); d["code"] != kind+"_log_export_task_not_ready" {
			t.Fatal(d)
		}
		processing, err := f.store.ClaimExport(ctx, tenant)
		if err != nil || processing.ID == "" {
			t.Fatal(err)
		}
		ready, err := f.store.FinishExport(ctx, processing, true)
		if err != nil {
			t.Fatal(err)
		}
		f.call("POST", issue, "", 404)
		if err = f.store.Objects.Create(ctx, *ready.Storage, []byte(data)); err != nil {
			t.Fatal(err)
		}
		result := f.call("POST", issue, "", 200)
		link, _ := result["download_url"].(string)
		if !strings.HasPrefix(link, "/files/log-exports/"+kind+"/"+task.ID+"?") {
			t.Fatal(result)
		}
		download(link, 200)
		download(strings.Replace(link, target, uuid.NewString(), 1), 403)
		download(strings.Replace(link, task.ID, uuid.NewString(), 1), 403)
		download(strings.Replace(link, "nonce=", "nonce=x", 1), 403)
		if tenant != f.tenant {
			pgtest.Exec(t, f.db, `UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1 AND account_id=$2`, tenant, f.account)
			f.call("POST", issue, "", 403)
			pgtest.Exec(t, f.db, `DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2`, tenant, f.account)
			f.call("POST", issue, "", 403)
		}
		if err = f.store.Objects.Remove(ctx, *ready.Storage); err != nil {
			t.Fatal(err)
		}
		download(link, 404)
	}
}
