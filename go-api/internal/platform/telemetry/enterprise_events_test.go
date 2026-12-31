package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	collect "go.opentelemetry.io/proto/otlp/collector/metrics/v1"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestEnterpriseEventDelivery(t *testing.T) {
	c := metricCollector{t: t, packets: make(chan *collect.ExportMetricsServiceRequest, 4)}
	c.start("http")
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = cache.Close() }()
	objects := blob.Local{Root: t.TempDir()}
	var log bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&log, nil))
	ctx := t.Context()
	api := NewEnterprise(ctx, "ENTERPRISE", "isolated", cache, objects, false, logger)
	worker := NewEnterprise(ctx, "ENTERPRISE", "isolated", cache, objects, true, logger)
	if api == nil || worker == nil {
		t.Fatal("disabled")
	}
	tenant, app := uuid.NewString(), uuid.NewString()
	secret := "private text"
	feedback := Feedback{User: uuid.NewString(), Conversation: uuid.NewString(), Message: uuid.NewString(), Source: "user", Rating: "like", Content: &secret}
	api.Feedback(ctx, tenant, app, feedback)
	ids, err := cache.ZRange(ctx, "isolated:go:enterprise_telemetry:due", 0, -1).Result()
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	raw, err := cache.Get(ctx, "isolated:go:enterprise_telemetry:body:"+ids[0]).Bytes()
	var event enterpriseEvent
	if err != nil || bytes.Contains(raw, []byte(secret)) || json.Unmarshal(raw, &event) != nil || event.Stored || event.Content != nil {
		t.Fatal("feedback content escaped")
	}
	for _, name := range []string{AppCreated, AppUpdated, AppDeleted} {
		api.App(ctx, name, tenant, app, "workflow")
	}
	api.App(ctx, AppCreated, "invalid", app, "workflow")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for {
				worked, err := worker.deliver(ctx)
				if err != nil {
					t.Error(err)
				}
				if !worked || err != nil {
					return
				}
			}
		})
	}
	wg.Wait()
	if ttl := server.TTL("isolated:telemetry:dedup:" + tenant + ":" + ids[0]); ttl != time.Hour {
		t.Fatal(ttl)
	}
	if err := api.queue.Enqueue(ctx, event.ID, event, time.Minute); err != nil {
		t.Fatal(err)
	}
	if ok, err := worker.deliver(ctx); err != nil || !ok {
		t.Fatal(ok, err)
	}
	worker.Close()
	text := log.String()
	if strings.Contains(text, secret) || strings.Count(text, "telemetry.metric_only") != 4 || !strings.Contains(text, feedback.Message) || !strings.Contains(text, feedback.User) {
		t.Fatal("invalid event logs")
	}
	select {
	case packet := <-c.packets:
		scope := packet.ResourceMetrics[0].ScopeMetrics[0]
		if scope.Scope.Name != "dify.enterprise" || len(scope.Metrics) != 4 {
			t.Fatal(scope.Scope.Name, len(scope.Metrics))
		}
		want := map[string]string{"dify.app.created.total": "{app}", "dify.app.updated.total": "{app}", "dify.app.deleted.total": "{app}", "dify.feedback.total": "{feedback}"}
		for _, m := range scope.Metrics {
			p := m.GetSum().DataPoints
			if m.Unit != want[m.Name] || len(p) != 1 || p[0].GetAsInt() != 1 {
				t.Fatal(m.Name, m.Unit)
			}
			attrs := map[string]string{}
			for _, v := range p[0].Attributes {
				attrs[v.Key] = v.Value.GetStringValue()
			}
			if attrs["tenant_id"] != tenant || attrs["app_id"] != app ||
				m.Unit == "{feedback}" && attrs["rating"] != "like" ||
				m.Name == "dify.app.created.total" && attrs["mode"] != "workflow" || strings.Contains(m.String(), feedback.User) {
				t.Fatal("incorrect counter dimensions", m.Name)
			}
			delete(want, m.Name)
		}
		if len(want) != 0 {
			t.Fatal(want)
		}
	case <-time.After(time.Second):
		t.Fatal("metrics were not flushed")
	}
}

func TestEnterpriseFeedbackStorage(t *testing.T) {
	c := metricCollector{t: t, packets: make(chan *collect.ExportMetricsServiceRequest, 4)}
	c.start("http")
	t.Setenv("ENTERPRISE_INCLUDE_CONTENT", "yes")
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = cache.Close() }()
	objects := blob.Local{Root: t.TempDir()}
	var log bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&log, nil))
	ctx := t.Context()
	api := NewEnterprise(ctx, "ENTERPRISE", "", cache, objects, false, logger)
	worker := NewEnterprise(ctx, "ENTERPRISE", "", cache, objects, true, logger)
	defer worker.Close()
	tenant, app := uuid.NewString(), uuid.NewString()
	content := strings.Repeat("large value ", 100000)
	f := Feedback{User: uuid.NewString(), Conversation: uuid.NewString(), Message: uuid.NewString(), Source: "admin", Rating: "dislike", Content: &content}
	for _, mode := range []string{"enabled", "missing", "disabled"} {
		log.Reset()
		api.Feedback(ctx, tenant, app, f)
		ids, err := cache.ZRange(ctx, "go:enterprise_telemetry:due", 0, -1).Result()
		if err != nil || len(ids) != 1 {
			t.Fatal(ids, err)
		}
		key := "telemetry/" + tenant + "/" + ids[0] + ".json"
		if data, err := objects.Read(ctx, key, 2<<20); err != nil || !bytes.Contains(data, []byte(content)) {
			t.Fatal("missing payload", err)
		}
		if mode == "missing" {
			if err := objects.Remove(ctx, key); err != nil {
				t.Fatal(err)
			}
		}
		worker.cfg.content = mode != "disabled"
		if ok, err := worker.deliver(ctx); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if strings.Contains(log.String(), content) != (mode == "enabled") || strings.Contains(log.String(), "rehydration_failed") != (mode == "missing") {
			t.Fatal("incorrect content handling", mode)
		}
		if _, err := objects.Read(ctx, key, 2<<20); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("retained payload", err)
		}
	}
}

func TestEnterpriseWorkflowRetry(t *testing.T) {
	e, spans, _, logs := testRecorder(t)
	server := miniredis.RunT(t)
	e.queue.Cache = redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = e.queue.Cache.Close() })
	e.queue.Prefix = "isolated"
	ctx := t.Context()
	scope := Scope{Tenant: uuid.NewString(), App: uuid.NewString()}
	run := uuid.NewString()
	count := 0
	e.ReadWorkflow = func(_ context.Context, s Scope, id string, draft bool) (WorkflowRecord, error) {
		count++
		if draft || id != run || scope != s {
			t.Fatal("invalid source lookup")
		}
		switch count {
		case 1, 2:
			return WorkflowRecord{}, errors.New("private database error")
		case 4:
			return WorkflowRecord{}, ErrSourceMissing
		case 5:
			return WorkflowRecord{Scope: Scope{Tenant: scope.Tenant, App: uuid.NewString()}, Run: run}, nil
		}
		return WorkflowRecord{Scope: s, Run: id, Workflow: uuid.NewString(), ExecutionSummary: ExecutionSummary{Status: "succeeded", Start: time.Unix(1, 0), End: time.Unix(2, 0)}}, nil
	}
	deliver := func() {
		t.Helper()
		if worked, err := e.deliver(ctx); !worked || err != nil {
			t.Fatal(worked, err)
		}
	}
	e.Workflow(ctx, scope, run, "external", false)
	ids, err := server.ZMembers("isolated:due")
	if err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
	dedup := "telemetry:dedup:" + scope.Tenant + ":" + ids[0]
	for _, delay := range []int64{5000, 10000} {
		before := time.Now().UnixMilli()
		deliver()
		score, err := server.ZScore("isolated:due", ids[0])
		if err != nil || int64(score) < before+delay || int64(score) > time.Now().UnixMilli()+delay || server.Exists(dedup) || len(spans.Ended()) != 0 {
			t.Fatal("retry did not retain source", score, err)
		}
		if err := e.queue.Cache.ZAdd(ctx, "isolated:due", redis.Z{Member: ids[0], Score: 0}).Err(); err != nil {
			t.Fatal(err)
		}
	}
	deliver()
	if !server.Exists(dedup) || len(spans.Ended()) != 1 || server.Exists("isolated:due") {
		t.Fatal("missing post-retry trace")
	}
	for range 2 {
		e.Workflow(ctx, scope, run, "external", false)
		deliver()
		if len(spans.Ended()) != 1 || server.Exists("isolated:due") {
			t.Fatal("wrong owner or missing source accepted")
		}
	}
	if strings.Contains(logs.String(), "private database error") {
		t.Fatal("source error exposed")
	}
}
