package repo

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/trigger/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestInspectorFanout(t *testing.T) {
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	defer func() { _ = client.Close() }()
	events := DebugEvents{Redis: client, Prefix: "test"}
	ctx := t.Context()
	p := run.Principal{App: uuid.NewString(), User: uuid.NewString(), Tenant: uuid.NewString(), Role: "account"}
	other, foreign := p, p
	other.User = uuid.NewString()
	foreign.Tenant = uuid.NewString()
	for _, actor := range []run.Principal{p, other, foreign, p} {
		if got, err := events.PollWebhook(ctx, actor, "n"); err != nil || got != nil {
			t.Fatal(got, err)
		}
	}
	route := domain.WebhookRoute{App: p.App, Tenant: p.Tenant, Node: "n"}
	event := domain.Fields{"node_id": "n", "payload": domain.Fields{"inputs": domain.Fields{"value": "v"}}}
	if n, err := events.NotifyWebhook(ctx, route, event); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := events.NotifyWebhook(ctx, route, event); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	for _, actor := range []run.Principal{p, other} {
		if v, err := events.PollWebhook(ctx, actor, "n"); err != nil || v["value"] != "v" {
			t.Fatal(v, err)
		}
	}
	for _, actor := range []run.Principal{p, foreign} {
		if v, err := events.PollWebhook(ctx, actor, "n"); err != nil || v != nil {
			t.Fatal(v, err)
		}
	}
	cache.FastForward(301 * time.Second)
	if n, err := events.NotifyWebhook(ctx, route, event); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	now := time.Date(2026, 12, 30, 1, 0, 10, 0, time.UTC)
	plan := domain.Schedule{Expression: "*/5 * * * *", Zone: "Asia/Shanghai"}
	if due, err := events.PollSchedule(ctx, p, "cron", plan, now); due || err != nil {
		t.Fatal(due, err)
	}
	if due, err := events.PollSchedule(ctx, p, "cron", plan, now.Add(time.Minute)); due || err != nil {
		t.Fatal(due, err)
	}
	var wg sync.WaitGroup
	var count atomic.Int32
	for range 8 {
		wg.Go(func() {
			due, err := events.PollSchedule(ctx, p, "cron", plan, now.Add(5*time.Minute))
			if err != nil {
				t.Error(err)
			}
			if due {
				count.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
}
