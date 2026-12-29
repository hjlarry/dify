package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/identity"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	triggerstore "github.com/langgenius/dify/go-api/internal/trigger/repo"
	triggerhttp "github.com/langgenius/dify/go-api/internal/trigger/transport"
	triggers "github.com/langgenius/dify/go-api/internal/trigger/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	workflowhttp "github.com/langgenius/dify/go-api/internal/workflow/transport"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestTriggerInspector(t *testing.T) {
	c, w := workflowtest.Host(t, "http://127.0.0.1:1", "local-test")
	_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
	db := c.Storage.PG
	events := triggerstore.DebugEvents{Redis: c.Storage.Redis, Prefix: "debug"}
	launcher := usecase.NewLauncher(w.Worker(), 4)
	t.Cleanup(func() { launcher.Close(5 * time.Second) })
	workflowhttp.API{Triggers: triggers.Debugger{Store: events}, Apps: &apps.Service{Auth: c.Auth}, Service: w, Tokens: tokens, Launcher: launcher, Required: c.Required}.Register(c.Mux)
	triggerhttp.API{Webhooks: triggers.Webhooks{Store: triggerstore.Store{Pool: db}, Debug: events, Files: w.Knowledge.Files, Users: tokens.Store}}.Register(c.Mux)
	graph := `{"nodes":[{"id":"hook","data":{"type":"trigger-webhook","method":"POST","body":[{"name":"text","type":"string","required":true}]}},{"id":"end","data":{"type":"end","outputs":[{"variable":"echo","value_selector":["hook","text"]}]}}],"edges":[{"source":"hook","target":"end"}]}`
	app := workflowtest.Request(t, c, graph).Target.App
	pgtest.Exec(t, db, `INSERT INTO workflows(tenant_id,app_id,created_by,type,version,graph,features,updated_at)
        SELECT tenant_id,app_id,created_by,type,'draft',graph,features,now() FROM workflows WHERE app_id=$1`, app)
	pgtest.Exec(t, db, `INSERT INTO workflow_webhook_triggers(tenant_id,app_id,node_id,webhook_id,created_by) VALUES($1,$2,'hook','inspector',$3)`, c.Tenant, app, c.Account)
	prefix := "apps/" + app + "/workflows/draft/"
	const single = "nodes/hook/trigger/run"
	send := func(want int) {
		t.Helper()
		c.Do("POST", "/triggers/webhook-debug/inspector", "application/json", strings.NewReader(`{"text":"received"}`), want)
	}
	waiting := func(path string, body engine.Fields) {
		t.Helper()
		doc := c.JSON("POST", prefix+path, body, 200)
		if doc["status"] != "waiting" || doc["retry_in"] != float64(2000) {
			t.Fatal(doc)
		}
	}
	send(409)
	waiting(single, nil)
	send(200)
	send(409)
	got := c.JSON("POST", prefix+single, nil, 200)
	if got["status"] != "succeeded" || got["outputs"].(engine.Fields)["text"] != "received" {
		t.Fatal(got)
	}
	waiting("trigger/run-all", engine.Fields{"node_ids": []string{"hook"}})
	send(200)
	stream := c.Do("POST", "/console/api/"+prefix+"trigger/run", "application/json", strings.NewReader(`{"node_id":"hook"}`), 200)
	if !bytes.Contains(stream, []byte("workflow_finished")) || !bytes.Contains(stream, []byte(`"echo":"received"`)) {
		t.Fatalf("debug response: %s", stream)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflow_trigger_logs").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	c.JSON("POST", prefix+"trigger/run", engine.Fields{"node_id": "end"}, 400)
	pgtest.Exec(t, db, `UPDATE workflows SET graph=$1 WHERE version='draft' AND app_id=$2`, strings.Replace(graph, `"type":"trigger-webhook"`, `"type":"trigger-schedule","mode":"cron","cron_expression":"* * * * *"`, 1), app)
	waiting("trigger/run", engine.Fields{"node_id": "hook"})
	got = c.JSON("POST", prefix+single, nil, 200)
	if got["status"] != "succeeded" {
		t.Fatal(got)
	}
}
