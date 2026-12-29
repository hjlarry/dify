package trigger_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/trigger/repo"
	"github.com/langgenius/dify/go-api/internal/trigger/usecase"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type billing struct {
	commercial.CommunityPorts
	deny             string
	reserved         []commercial.QuotaRequest
	charges, refunds []commercial.UsageReport
	lose             bool
}

func (b *billing) Reserve(_ context.Context, q commercial.QuotaRequest) (commercial.QuotaCheckResult, error) {
	b.reserved = append(b.reserved, q)
	return commercial.QuotaCheckResult{Allowed: b.deny != q.Resource, ReservationID: "r-" + q.RequestID}, nil
}
func (b *billing) ReportUsage(_ context.Context, r commercial.UsageReport) error {
	b.charges = append(b.charges, r)
	return nil
}
func (b *billing) Release(_ context.Context, r commercial.UsageReport) error {
	b.refunds = append(b.refunds, r)
	if b.lose {
		b.lose = false
		return errors.New("lost acknowledgment")
	}
	return nil
}

func TestWebhookAndPluginDispatch(t *testing.T) {
	var calls atomic.Int32
	var mode atomic.Value
	mode.Store("ok")
	daemon := mock.New(t, func(w http.ResponseWriter, _ *http.Request, c mock.Call) {
		switch c.Path {
		case "management/trigger":
			mock.Reply(w, triggerDeclaration(c))
		case "dispatch/trigger/dispatch_event":
			mock.Send(w, callbackResult("incident"))
		case "dispatch/trigger/invoke_event":
			calls.Add(1)
			data := c.Body["data"].(obj)
			if c.Identifier != testPlugin || c.Body["user_id"] != "sender" || data["event"] != "incident" || fmt.Sprint(data["parameters"].(obj)["severity"]) != "2" || data["payload"].(obj)["from"] != "signed" {
				t.Error("wrong event invocation")
			}
			switch mode.Load() {
			case "fail":
				_ = json.NewEncoder(w).Encode(obj{"code": 1, "message": "provider private failure"})
			case "cancel":
				mock.Send(w, obj{"cancelled": true})
			default:
				mock.Send(w, obj{"variables": `{"name":"accepted"}`, "cancelled": false})
			}
		default:
			t.Error(c.Path)
		}
	})
	h := hooksAt(t, daemon.URL, mock.Key)
	ctx := t.Context()
	db := h.Storage.PG
	store := repo.Store{Pool: db}
	webhook := h.webhook(t, "ticket", `"method":"POST","body":[{"name":"title","type":"string"}]`, `{"variable":"name","value_selector":["hook","title"]}`)
	h.call(t, "POST", "webhook/ticket", "", `{"title":"received"}`, 200, false)
	if result := h.run(t, webhook, "webhook"); result["name"] != "received" {
		t.Fatal(result)
	}
	app, _, endpoint := h.subscription(t)
	bill := &billing{}
	h.engine.Admission.Cloud, h.engine.Admission.SaaS = true, bill
	worker := usecase.PluginWorker{Plugins: h.api.Plugins, Queue: store, Users: h.api.Webhooks.Users, Dispatcher: h.api.Webhooks.Dispatcher, Admission: h.engine.Admission}
	send := func() {
		t.Helper()
		h.call(t, "POST", "plugin/"+endpoint, "application/json", "{}", 202, false)
	}
	process := func(fail bool) {
		t.Helper()
		ok, err := worker.RunOnce(ctx)
		if !ok || (err != nil) != fail {
			t.Fatal(ok, err)
		}
	}
	count := func(table string, expected int) {
		t.Helper()
		var total int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE app_id=$1", app).Scan(&total); err != nil || total != expected {
			t.Fatal(table, total, expected, err)
		}
	}
	var graph string
	if err := db.QueryRow(ctx, "SELECT graph FROM workflows WHERE app_id=$1", app).Scan(&graph); err != nil {
		t.Fatal(err)
	}
	debugger := usecase.Debugger{Store: repo.DebugEvents{Redis: h.Storage.Redis}, Plugins: h.api.Plugins}
	principal := run.Principal{Tenant: h.Tenant, User: h.Account, Role: "account", App: app}
	poll := func() obj {
		t.Helper()
		_, in, err := debugger.PollTrigger(ctx, principal, graph, []string{"hook"}, true)
		if err != nil {
			t.Fatal(err)
		}
		return in
	}
	if poll() != nil {
		t.Fatal("premature delivery")
	}
	send()
	if calls.Load() != 0 {
		t.Fatal("synchronous invocation")
	}
	if poll()["name"] != "accepted" || poll() != nil {
		t.Fatal("lost or repeated debug event")
	}
	count("workflow_runs", 0)
	process(false)
	if ok, err := worker.RunOnce(ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
	if got := h.run(t, app, "plugin"); got["name"] != "accepted" {
		t.Fatal(got)
	}
	var log, meta string
	if err := db.QueryRow(ctx, "SELECT id::text,trigger_metadata FROM workflow_trigger_logs WHERE app_id=$1", app).Scan(&log, &meta); err != nil || !strings.Contains(meta, "alert.svg") || strings.Contains(meta, "credentials") {
		t.Fatal(meta, err)
	}
	if len(bill.reserved) != 2 || len(bill.charges) != 2 || bill.reserved[0].Resource != commercial.Trigger || bill.reserved[0].RequestID != log ||
		bill.charges[0].RunID != log || bill.charges[0].ReservationID != "r-"+log || bill.charges[1].Resource != commercial.Workflow {
		t.Fatal("incorrect reservation hand-off", bill)
	}
	mode.Store("cancel")
	send()
	process(false)
	count("workflow_trigger_logs", 1)
	bill.lose = true
	process(true)
	pgtest.Exec(t, db, "UPDATE go_trigger_refunds SET available_at=now()-interval '1 s'")
	process(false)
	if len(bill.refunds) != 2 || bill.refunds[0].ReservationID != bill.refunds[1].ReservationID {
		t.Fatal("refund retry", bill)
	}
	mode.Store("fail")
	send()
	process(true)
	process(false)
	count("workflow_trigger_logs", 2)
	var failure string
	if err := db.QueryRow(ctx, "SELECT error FROM workflow_trigger_logs WHERE app_id=$1 AND status='failed'", app).Scan(&failure); err != nil || failure == "" || strings.Contains(failure, "private") {
		t.Fatal(failure, err)
	}
	mode.Store("ok")
	bill.deny = commercial.Workflow
	send()
	process(true)
	process(false)
	if len(bill.charges) != 2 || len(bill.refunds) != 4 || bill.refunds[3].Resource != commercial.Trigger {
		t.Fatal("denied admission", bill)
	}
	bill.deny = commercial.Trigger
	prior := calls.Load()
	send()
	if ok, err := worker.RunOnce(ctx); !ok || !errors.Is(err, execution.ErrTriggerQuota) {
		t.Fatal(ok, err)
	}
	if calls.Load() != prior {
		t.Fatal("denied event reached plugin")
	}
	count("workflow_runs", 2)
	var failures int
	err := db.QueryRow(ctx, `SELECT count(*) FROM workflow_runs r JOIN workflow_trigger_logs l ON l.workflow_run_id=r.id
        JOIN workflow_app_logs a ON a.workflow_run_id=r.id AND a.tenant_id=r.tenant_id AND a.app_id=r.app_id
        WHERE r.app_id=$1 AND l.status='failed' AND r.status='failed' AND l.error=r.error AND r.total_steps=0
        AND r.total_tokens=0 AND r.triggered_from='plugin' AND r.finished_at IS NOT NULL AND r.task_id IS NULL
        AND a.created_from='service-api' AND r.inputs::jsonb->>'event_name'='incident' AND r.inputs::jsonb->>'plugin_trigger_id' IS NOT NULL`, app).Scan(&failures)
	if err != nil || failures != 1 {
		t.Fatal(failures, err)
	}
	send()
	if ok, err := worker.RunOnce(ctx); ok || err != nil {
		t.Fatal("rate-limited event reached queue", ok, err)
	}
}
