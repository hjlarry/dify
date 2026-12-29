package trigger_test

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/trigger/repo"
	"github.com/langgenius/dify/go-api/internal/trigger/transport"
	"github.com/langgenius/dify/go-api/internal/trigger/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type hookHost struct {
	*consoletest.Console
	engine *workflow.Service
	api    transport.API
}

func hooks(t *testing.T) *hookHost {
	return hooksAt(t, "http://127.0.0.1:1", "local-test")
}

func hooksAt(t *testing.T, url, key string) *hookHost {
	c, w := workflowtest.Host(t, url, key)
	_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	db := repo.Store{Pool: c.Storage.PG}
	api := transport.API{TriggerURL: "https://receive.test/", WebhookBodyLimit: 1024, Webhooks: usecase.Webhooks{Users: tokens.Store, Store: db, Files: w.Knowledge.Files, Dispatcher: usecase.Dispatcher{Store: db, Workflows: w}}}
	api.Plugins = usecase.Plugins{Store: db, Drafts: w.Providers.Store, Client: w.Client.(usecase.TriggerClient), Vault: w.Providers.Vault, TriggerURL: api.TriggerURL, Debug: repo.DebugEvents{Redis: c.Storage.Redis}}
	api.Register(c.Mux)
	return &hookHost{c, w, api}
}

func (h *hookHost) webhook(t *testing.T, id, config, outputs string) string {
	graph := `{"nodes":[{"id":"hook","data":{"type":"trigger-webhook",` + config + `}},{"id":"end","data":{"type":"end","outputs":[` + outputs + `]}}],"edges":[{"source":"hook","target":"end"}]}`
	app := workflowtest.Request(t, h.Console, graph).Target.App
	db := h.Storage.PG
	pgtest.Exec(t, db, `INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at) VALUES ($1,$2,'hook','trigger-webhook','entry','enabled',now())`, h.Tenant, app)
	pgtest.Exec(t, db, `INSERT INTO workflow_webhook_triggers(tenant_id,app_id,node_id,webhook_id,created_by) VALUES($1,$2,'hook',$3,$4)`, h.Tenant, app, id, h.Account)
	return app
}

func (h *hookHost) call(t *testing.T, method, path, media, data string, status int, chunked bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "/triggers/"+path, strings.NewReader(data))
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	r.Header.Set("X-Trace", "native")
	if chunked {
		r.ContentLength = -1
	}
	w := httptest.NewRecorder()
	h.Mux.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s %s: %d want %d: %s", method, path, w.Code, status, w.Body.String())
	}
	return w
}

func (h *hookHost) run(t *testing.T, app, kind string) map[string]any {
	t.Helper()
	db := h.Storage.PG
	ctx := t.Context()
	var id string
	if err := db.QueryRow(ctx, "SELECT workflow_run_id::text FROM workflow_trigger_logs WHERE app_id=$1 AND status='queued'", app).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if ok, err := h.engine.Worker().RunOnce(ctx, id); !ok || err != nil {
		t.Fatal(ok, err)
	}
	var status, output, errText, source, actor, session string
	err := db.QueryRow(ctx, `SELECT l.status,coalesce(l.outputs,''),coalesce(l.error,''),r.triggered_from,u.type,u.session_id
        FROM workflow_trigger_logs l JOIN workflow_runs r ON r.id=l.workflow_run_id AND r.status=l.status
        JOIN end_users u ON u.id=r.created_by AND u.tenant_id=r.tenant_id AND u.app_id=r.app_id
        WHERE r.id=$1 AND u.id::text=l.created_by AND l.created_by_role='end_user' AND r.total_steps=2`, id).Scan(&status, &output, &errText, &source, &actor, &session)
	if err != nil || status != "succeeded" || actor != "trigger" || source != kind || session == "" {
		t.Fatalf("status %q actor %q via %q session %q: %s %v", status, actor, source, session, errText, err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(output), &got); err != nil {
		t.Fatal(err, output)
	}
	return got
}

func TestNativeWebhook(t *testing.T) {
	h := hooks(t)
	db := h.Storage.PG
	app := h.webhook(t, "native", `"method":"POST","headers":[{"name":"X_Trace","required":true}],"params":[{"name":"count","type":"number","required":true}],"body":[{"name":"ok","type":"boolean","required":true}],"status_code":202,"response_body":"[1,2]"`, `{"variable":"count","value_selector":["hook","count"]},{"variable":"ok","value_selector":["hook","ok"]},{"variable":"source","value_selector":["hook","X_Trace"]}`)
	const path = "webhook/native?count=42&count=7"
	for _, method := range []string{"GET", "HEAD", "DELETE", "PUT", "PATCH", "OPTIONS"} {
		w := h.call(t, method, path, "", "", 400, false)
		if !strings.Contains(w.Body.String(), "HTTP method mismatch") {
			t.Fatal(w.Body.String())
		}
	}
	for _, body := range []string{"{}", `{"ok":1}`, `{`, `{"ok":true,"extra":[1e500]}`} {
		h.call(t, "POST", path, "", body, 400, false)
	}
	for _, chunked := range []bool{false, true} {
		h.call(t, "POST", path, "", strings.Repeat("x", 1025), 413, chunked)
	}
	for _, status := range []string{"disabled", "unauthorized", "rate_limited"} {
		pgtest.Exec(t, db, "UPDATE app_triggers SET status=$1 WHERE app_id=$2", status, app)
		code := 404
		if status == "rate_limited" {
			code = 429
		}
		w := h.call(t, "POST", path, "", "{", code, false)
		if code == 404 && (w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Body.String(), "<!doctype html>")) {
			t.Fatal(w.Body.String())
		}
	}
	pgtest.Exec(t, db, `INSERT INTO workflows(tenant_id,app_id,created_by,type,version,graph,features,updated_at)
        SELECT tenant_id,app_id,created_by,type,'draft',replace(graph,'"POST"','"PUT"'),features,now() FROM workflows WHERE app_id=$1`, app)
	w := h.call(t, "PUT", "webhook-debug/native?count=3", "", `{"ok":true}`, 409, false)
	if !strings.Contains(w.Body.String(), "https://receive.test/triggers/webhook/native") {
		t.Fatal(w.Body.String())
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_trigger_logs").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	pgtest.Exec(t, db, "UPDATE app_triggers SET status='enabled' WHERE app_id=$1", app)
	w = h.call(t, "POST", path, "application/json; charset=utf-8", `{"ok":true,"n":18446744073709551617}`, 202, true)
	if strings.TrimSpace(w.Body.String()) != "[1,2]" {
		t.Fatal(w.Body.String())
	}
	var exact string
	if err := db.QueryRow(t.Context(), "SELECT inputs::jsonb->'webhook_body'->>'n' FROM workflow_trigger_logs").Scan(&exact); err != nil || exact != "18446744073709551617" {
		t.Fatal(exact, err)
	}
	got := h.run(t, app, "webhook")
	if got["count"] != float64(42) || got["ok"] != true || got["source"] != "native" {
		t.Fatal(got)
	}
}

func TestWebhookFile(t *testing.T) {
	h := hooks(t)
	for _, binary := range []bool{false, true} {
		id, media, data := "bytes", "application/octet-stream", "file bytes"
		if !binary {
			id = "multipart"
			var buf bytes.Buffer
			writer := multipart.NewWriter(&buf)
			for _, value := range []string{"file bytes", "second"} {
				part, err := writer.CreateFormFile("doc", "some.txt")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write([]byte(value)); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			media, data = writer.FormDataContentType(), buf.String()
		}
		typ, _, _ := strings.Cut(media, ";")
		app := h.webhook(t, id, `"method":"PATCH","content_type":"`+typ+`","body":[{"name":"doc","type":"file","required":true}]`, `{"variable":"doc","value_selector":["hook","doc"]}`)
		h.call(t, "PATCH", "webhook/"+id, media, data, 200, false)
		got := h.run(t, app, "webhook")
		doc, ok := got["doc"].(map[string]any)
		if !ok || doc["transfer_method"] != "tool_file" || doc["size"] != float64(10) {
			t.Fatal(got)
		}
		var file string
		if err := h.Storage.PG.QueryRow(t.Context(), `SELECT f.id::text FROM tool_files f JOIN end_users u ON f.user_id=u.id AND f.tenant_id=u.tenant_id WHERE u.app_id=$1 AND u.type='trigger'`, app).Scan(&file); err != nil {
			t.Fatal(err)
		}
		files := h.engine.Knowledge.Files
		u, err := files.Store.ToolFile(t.Context(), h.Tenant, file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(u.Key, "tools/"+h.Tenant+"/") {
			t.Fatal(u.Key)
		}
		if _, err := files.Store.ToolFile(t.Context(), app, file); err == nil {
			t.Fatal("other tenant read tool file")
		}
		content, err := files.Objects.Read(t.Context(), u.Key, u.Size)
		if err != nil || string(content) != "file bytes" {
			t.Fatal(string(content), err)
		}
	}
}
