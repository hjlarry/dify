package telemetry

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestEnterpriseChatActivities(t *testing.T) {
	for _, content := range []bool{false, true} {
		ctx := t.Context()
		server := miniredis.RunT(t)
		e, spans, reader, log := testRecorder(t)
		e.cfg.content = content
		e.queue.Prefix = "events"
		e.queue.Cache = redis.NewClient(&redis.Options{Addr: server.Addr()})
		t.Cleanup(func() { _ = e.queue.Cache.Close() })
		id := uuid.NewString
		sc := Scope{Tenant: id(), App: id()}
		const secret = "private-data"
		m := MessageRecord{Scope: sc, ID: id(), Conversation: id(), EndUser: id(), AppLog: id(), Run: id(), Query: secret, Usage: TokenUsage{Total: 9, Model: "demo", Provider: "sample"}}
		dataset := id()
		e.ReadMessage = func(_ context.Context, s Scope, message string) (MessageRecord, error) {
			if s != sc || message != m.ID {
				t.Fatal("invalid message scope")
			}
			return m, nil
		}
		e.ReadEmbeddings = func(_ context.Context, tenant string, ids []string) (map[string]EmbeddingModel, error) {
			if tenant != sc.Tenant || len(ids) != 1 || ids[0] != dataset {
				t.Fatal("wrong dataset lookup")
			}
			return map[string]EmbeddingModel{dataset: {Model: "embed", Provider: "local"}}, nil
		}
		e.Title(ctx, sc, m.EndUser, m.Conversation, m.ID, secret, "title", .1)
		e.Moderation(ctx, sc, m.ID, "", secret, secret)
		e.Suggestions(ctx, sc, m.ID, []string{secret}, .6)
		e.Tool(ctx, sc, m.ID, "", "demo", json.RawMessage(`{"q":"private-data"}`), secret, 2)
		doc := RetrievedDocument{Dataset: dataset, Name: "docs", Document: id(), Segment: id(), Score: .9}
		e.Retrieval(ctx, sc, m.ID, "", []RetrievedDocument{doc, doc}, .5)
		ids, err := server.ZMembers("events:due")
		if err != nil || len(ids) != 5 {
			t.Fatal(ids, err)
		}
		for _, k := range ids {
			raw, err := server.Get("events:body:" + k)
			if err != nil || !content && strings.Contains(raw, secret) {
				t.Fatal("content in queue")
			}
			if ok, err := e.deliver(ctx); !ok || err != nil {
				t.Fatal(err)
			}
		}
		if strings.Contains(log.String(), secret) != content || len(spans.Ended()) != 0 {
			t.Fatal("incorrect content policy")
		}
		var seen int
		for _, row := range strings.Split(strings.TrimSpace(log.String()), "\n") {
			var l struct {
				Trace  string         `json:"trace_id"`
				Fields map[string]any `json:"attributes"`
			}
			if json.Unmarshal([]byte(row), &l) != nil {
				t.Fatal("invalid structured log")
			}
			attrs := l.Fields
			target, trace := m.ID, m.ID
			switch attrs["dify.event.name"] {
			case suggestionsRun, moderationRun:
				trace, target = m.AppLog, m.AppLog
			case retrievalRun:
				trace = m.Run
				if attrs["dify.retrieval.document_count"] != float64(2) {
					t.Fatal("document count")
				}
			case toolRun:
				if content && attrs["dify.tool.config"] != "{}" {
					t.Fatal("wrong config")
				}
			case titleRun:
			default:
				t.Fatal("unknown event")
			}
			if l.Trace != strings.ReplaceAll(trace, "-", "") || attrs["dify.message.id"] != target {
				t.Fatal("wrong correlation")
			}
			seen++
		}
		var data metricdata.ResourceMetrics
		if err = reader.Collect(ctx, &data); err != nil {
			t.Fatal(err)
		}
		counts := map[string]int64{}
		for _, counter := range data.ScopeMetrics[0].Metrics {
			if sum, ok := counter.Data.(metricdata.Sum[int64]); ok {
				for _, p := range sum.DataPoints {
					value := func(key string) string { a, _ := p.Attributes.Value(attribute.Key(key)); return a.AsString() }
					switch counter.Name {
					case "dify.requests.total":
						kind := value("type")
						tenant, app := "", ""
						if kind == "dataset_retrieval" || kind == "generate_name" {
							tenant, app = sc.Tenant, sc.App
						}
						if value("tenant_id") != tenant || value("app_id") != app {
							t.Fatal(kind, p.Attributes)
						}
						counts[kind] += p.Value
					case "dify.dataset.retrievals.total":
						if value("dataset_id") != dataset || value("embedding_model") != "embed" || value("embedding_model_provider") != "local" || value("tenant_id") != sc.Tenant {
							t.Fatal("wrong dataset labels")
						}
						counts["dataset"] += p.Value
					default:
						t.Fatal(counter.Name)
					}
				}
			}
		}
		if seen != 5 || len(counts) != 6 {
			t.Fatal(seen, counts)
		}
		for _, kind := range []string{"moderation", "tool", "suggested_question", "generate_name", "dataset_retrieval", "dataset"} {
			if counts[kind] != 1 {
				t.Fatal(counts)
			}
		}
	}
}
