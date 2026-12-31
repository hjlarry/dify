package repo

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestOpenJobStore(t *testing.T) {
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	defer func() { _ = client.Close() }()
	store := OpenJobs{Cache: client, Prefix: "one", TTL: time.Hour}
	ctx := t.Context()
	p := run.Principal{Tenant: "11111111-1111-4111-8111-111111111111", App: "22222222-2222-4222-8222-222222222222", User: "33333333-3333-4333-8333-333333333333", Role: "end-user"}
	makeJob := func() domain.OpenJob {
		j, err := domain.NewOpenJob(domain.Caller{Principal: p, Mode: "workflow"}, "run.console_app.workflow", "key:任务", "")
		if err != nil || j.ID != "64b0a70a-fb36-5f36-ac3d-b8ff7648fb1c" {
			t.Fatal("job ID differs from 1.21.1", err)
		}
		return j
	}
	var group sync.WaitGroup
	var wins atomic.Int32
	runs := make([]string, 16)
	for i := range runs {
		candidate := makeJob()
		group.Go(func() {
			j, ok, err := store.Claim(ctx, p, candidate)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				wins.Add(1)
			}
			runs[i] = j.Run
		})
	}
	group.Wait()
	if wins.Load() != 1 {
		t.Fatal("nonexclusive claim", wins.Load())
	}
	for _, r := range runs {
		if r != runs[0] {
			t.Fatal("retry used a different run")
		}
	}
	id := makeJob().ID
	j, err := store.Get(ctx, p, id)
	if err != nil || j.Run != runs[0] || j.Stop || j.Ending != nil {
		t.Fatal("wrong initial record", err)
	}
	key := "one:run_job:" + p.Tenant + ":" + id
	raw := cache.HGet(key, "record")
	if !json.Valid([]byte(raw)) || !strings.Contains(raw, `"caller_role":"end_user"`) || strings.Contains(raw, "key:任务") || cache.TTL(key) != time.Hour {
		t.Fatal("incompatible record")
	}
	for _, field := range []string{"role", "app", "actor", "tenant"} {
		other := p
		switch field {
		case "role":
			other.Role = "account"
		case "app":
			other.App = uuid.NewString()
		case "actor":
			other.User = uuid.NewString()
		case "tenant":
			other.Tenant = uuid.NewString()
		}
		if _, err := store.Get(ctx, other, id); !errors.Is(err, domain.ErrOpenJob) {
			t.Fatal("owner bypass", field, err)
		}
	}
	task, message, conversation := uuid.NewString(), uuid.NewString(), uuid.NewString()
	cache.FastForward(20 * time.Minute)
	if err := store.Attach(ctx, j, task, message, conversation); err != nil || cache.TTL(key) != time.Hour {
		t.Fatal("attach", err)
	}
	if err := store.RequestStop(ctx, j); err != nil {
		t.Fatal(err)
	}
	if err := store.Keep(ctx, j, 7*24*time.Hour); err != nil || cache.TTL(key) != 7*24*time.Hour {
		t.Fatal("pause retention", err)
	}
	if err := store.Keep(ctx, j, time.Hour); err != nil || cache.TTL(key) != 7*24*time.Hour {
		t.Fatal("shortened retention", err)
	}
	if ok, err := store.Settle(ctx, j, domain.JobEnding{Status: "stopped"}); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := store.Settle(ctx, j, domain.JobEnding{Status: "failed"}); ok || err != nil {
		t.Fatal("overwritten ending", ok, err)
	}
	latest, err := store.Get(ctx, p, id)
	if err != nil || !latest.Stop || latest.Ending.Status != "stopped" || *latest.Task != task || *latest.Message != message || *latest.Conversation != conversation {
		t.Fatal("missing changes", err)
	}
	cache.FastForward(2 * time.Hour)
	if _, err := store.Get(ctx, p, id); !errors.Is(err, domain.ErrOpenJob) {
		t.Fatal("expired job", err)
	}
	if err := store.RequestStop(ctx, j); !errors.Is(err, domain.ErrOpenJob) || cache.Exists(key) {
		t.Fatal("resurrected expired job", err)
	}
	fresh, ok, err := store.Claim(ctx, p, makeJob())
	if !ok || err != nil || fresh.Run == j.Run {
		t.Fatal(ok, err)
	}
	if err := store.Discard(ctx, j); err != nil || !cache.Exists(key) {
		t.Fatal("removed replacement", err)
	}
	if err := store.Attach(ctx, j, task, "", ""); !errors.Is(err, domain.ErrOpenJob) {
		t.Fatal("stale mutation", err)
	}
	if err := store.Discard(ctx, fresh); err != nil || cache.Exists(key) {
		t.Fatal("discard", err)
	}
}

func TestOpenJobReadsLegacyHash(t *testing.T) {
	cache := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: cache.Addr()})
	defer func() { _ = client.Close() }()
	store := OpenJobs{Cache: client, TTL: 24 * time.Hour}
	p := run.Principal{Tenant: uuid.NewString(), App: uuid.NewString(), User: uuid.NewString(), Role: "account"}
	id, rid := uuid.NewString(), uuid.NewString()
	key := "run_job:" + p.Tenant + ":" + id
	record := `{"id": "` + id + `", "owner": {"tenant_id": "` + p.Tenant + `", "app_id": "` + p.App + `", "caller_role": "account", "caller_id": "` + p.User + `"}, "mode": "workflow", "op": "run.console_app.workflow", "started_at": "2026-03-26T01:02:03", "task_id": null, "run_id": "` + rid + `", "message_id": null, "conversation_id": null, "stop_requested": false, "ending": null}`
	cache.HSet(key, "record", record, "stop_requested", "true", "ending", `{"status":"failed","failure":"run_stalled","error":null}`, "future", "123")
	j, err := store.Get(t.Context(), p, id)
	if err != nil || j.Run != rid || !j.Stop || j.Ending == nil || *j.Ending.Failure != "run_stalled" {
		t.Fatal(err)
	}
	if err := store.Keep(t.Context(), j, time.Hour); err != nil {
		t.Fatal(err)
	}
	if cache.HGet(key, "record") != record {
		t.Fatal("changed source record")
	}
}
