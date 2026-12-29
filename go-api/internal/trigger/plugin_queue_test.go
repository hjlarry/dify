package trigger_test

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	"github.com/langgenius/dify/go-api/internal/trigger/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

const testProvider = "org/alerts/alerts"
const testPlugin = "org/alerts:1.0.0@digest"

func (h *hookHost) subscription(t *testing.T) (string, string, string) {
	t.Helper()
	id, endpoint := uuid.NewString(), uuid.NewString()
	graph := fmt.Sprintf(`{"nodes":[{"id":"hook","data":{"type":"trigger-plugin","provider_id":"org/alerts/alerts","plugin_id":"org/alerts","subscription_id":"%s","event_name":"incident","plugin_unique_identifier":"org/alerts:1.0.0@digest","event_parameters":{"severity":{"type":"constant","value":2}}}},{"id":"end","data":{"type":"end","outputs":[{"variable":"name","value_selector":["hook","name"]}]}}],"edges":[{"source":"hook","target":"end"}]}`, id)
	app := workflowtest.Request(t, h.Console, graph).Target.App
	db := h.Storage.PG
	pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,parameters,properties,credentials,credential_type,credential_expires_at,expires_at)
        VALUES($1,$1::uuid::text,$2,$3,$4,$5,'{"filter":"test"}','{}','{}','unauthorized',-1,-1)`, id, h.Tenant, h.Account, testProvider, endpoint)
	pgtest.Exec(t, db, `INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at) VALUES ($1,$2,'hook','trigger-plugin','entry','enabled',now())`, h.Tenant, app)
	pgtest.Exec(t, db, `INSERT INTO workflow_plugin_triggers(tenant_id,app_id,node_id,subscription_id,provider_id,event_name) VALUES($1,$2,'hook',$3,$4,'incident')`, h.Tenant, app, id, testProvider)
	return app, id, endpoint
}

func TestPluginQueueRecovery(t *testing.T) {
	h := hooks(t)
	app, sid, endpoint := h.subscription(t)
	ctx := t.Context()
	db := h.Storage.PG
	store := repo.Store{Pool: db}
	sub, err := store.Endpoint(ctx, endpoint)
	if err != nil || sub.ID != sid || sub.Tenant != h.Tenant {
		t.Fatal(sub.ID, err)
	}
	c := domain.Callback{ID: uuid.NewString(), Tenant: h.Tenant, Subscription: sid, Provider: testProvider, Endpoint: endpoint, Identifier: testPlugin,
		Session: "sender", Raw: []byte("signed data"), Payload: domain.Fields{"source": "alert"}, Events: []string{"incident", "other"}}
	if err := store.Accept(ctx, c); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Callback(ctx, uuid.NewString(), c.ID, false); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal("wrong tenant", err)
	}
	body, err := store.Callback(ctx, h.Tenant, c.ID, true)
	if err != nil || string(body.Raw) != string(c.Raw) || body.Payload["source"] != "alert" {
		t.Fatal(err)
	}
	claim := func() domain.PluginTask {
		t.Helper()
		var wg sync.WaitGroup
		tasks := make(chan domain.PluginTask, 8)
		for range cap(tasks) {
			wg.Go(func() {
				task, ok, err := store.ClaimPlugin(ctx, 60)
				if err != nil {
					t.Error(err)
				}
				if ok {
					tasks <- task
				}
			})
		}
		wg.Wait()
		if len(tasks) != 1 {
			t.Fatalf("claimed %d times", len(tasks))
		}
		return <-tasks
	}
	first := claim()
	if first.App != app || first.Interrupted {
		t.Fatal(first)
	}
	if _, err := store.PluginNode(ctx, first); err != nil {
		t.Fatal(err)
	}
	expire := func() { pgtest.Exec(t, db, "UPDATE go_trigger_deliveries SET available_at=now() - interval '1 s'") }
	expire()
	second := claim()
	if second.Log != first.Log || second.Lease == first.Lease || second.Interrupted {
		t.Fatal("invalid redelivery")
	}
	if err := store.Invoking(ctx, first, 60); !errors.Is(err, domain.ErrInvocationLease) {
		t.Fatal("stale start", err)
	}
	second.Reservation = "reserve-1"
	if err := store.Invoking(ctx, second, 60); err != nil {
		t.Fatal(err)
	}
	expire()
	lost := claim()
	if !lost.Interrupted || lost.Reservation != "reserve-1" {
		t.Fatal("unrecorded external effect")
	}
	if _, err := store.SavePlugin(ctx, second); !errors.Is(err, domain.ErrInvocationLease) {
		t.Fatal("stale completion", err)
	}
	lost.Actor = uuid.NewString()
	if err := store.FinishPlugin(ctx, lost, "failed", "unknown"); err != nil {
		t.Fatal(err)
	}
	c.ID = uuid.NewString()
	if err := store.Accept(ctx, c); err != nil {
		t.Fatal(err)
	}
	task := claim()
	task.Reservation = "reserve-2"
	task.Actor = uuid.NewString()
	task.Inputs = domain.Fields{"text": "restored"}
	if err := store.Invoking(ctx, task, 60); err != nil {
		t.Fatal(err)
	}
	saved, err := store.SavePlugin(ctx, task)
	if err != nil || saved.Log != task.Log {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE workflow_trigger_logs SET triggered_at=now() - interval '1 h'")
	pgtest.Exec(t, db, "UPDATE go_trigger_callbacks SET expires_at=now() - interval '1 s'")
	if err := store.TrimPlugins(ctx); err != nil {
		t.Fatal(err)
	}
	jobs, err := store.Interrupted(ctx, 10)
	if err != nil || len(jobs) != 1 || jobs[0].Reservation != "reserve-2" || jobs[0].Inputs["text"] != "restored" || jobs[0].Task == saved.Task {
		t.Fatal(jobs, err)
	}
	if err := store.Reject(ctx, jobs[0], "failed", "test", false); err != nil {
		t.Fatal(err)
	}
	if err := store.TrimPlugins(ctx); err != nil {
		t.Fatal(err)
	}
	// The cancelled external call and rejected workflow admission each
	// leave one durable release. A lost acknowledgment reuses the same ID.
	remaining := map[string]string{lost.Log: "reserve-1", task.Log: "reserve-2"}
	for range 2 {
		d, ok, err := store.ClaimRefund(ctx)
		if err != nil || !ok || d.Reservation == "" || remaining[d.Log] != d.Reservation || d.App != app {
			t.Fatal(d, ok, err)
		}
		delete(remaining, d.Log)
		if err = store.Refunded(ctx, d); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := store.ClaimRefund(ctx); ok || err != nil {
		t.Fatal(ok, err)
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM go_trigger_callbacks").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
