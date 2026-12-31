package telemetry

import (
	"context"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
)

func TestEnterprisePromptSignals(t *testing.T) {
	e, spans, reader, logs := testRecorder(t)
	server := miniredis.RunT(t)
	e.queue.Cache = redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = e.queue.Cache.Close() })
	e.queue.Prefix = "prompt"
	e.objects = blob.Local{Root: t.TempDir()}
	ctx := t.Context()
	tenant, app := uuid.NewString(), uuid.NewString()
	e.ReadNames = func(_ context.Context, s Scope) (string, string, error) {
		if s.Tenant != tenant || s.App != "" && s.App != app {
			return "", "", ErrSourceMissing
		}
		return s.App, "workspace", nil
	}
	const private = "private-prompt"
	input, output := int64(2), int64(4)
	u := TokenUsage{Provider: "test", Model: "demo", Total: 6, Prompt: &input, Completion: &output}
	for _, op := range []string{"rule_generate", "code_generate", "structured_output", "instruction_modify"} {
		sc := Scope{Tenant: tenant, App: app}
		if op == "structured_output" {
			sc.App = ""
		}
		message, failure := private, ""
		e.cfg.content = op == "instruction_modify"
		if e.cfg.content {
			message = strings.Repeat(private, 90000)
		}
		if op == "code_generate" {
			failure = private
		}
		e.Prompt(ctx, sc, PromptGeneration{Usage: u, Duration: .35, Operation: op}, message, private, failure)
		ids, err := server.ZMembers("prompt:due")
		if err != nil || len(ids) != 1 {
			t.Fatal(ids, err)
		}
		body, err := server.Get("prompt:body:" + ids[0])
		if err != nil || strings.Contains(body, private) || strings.Contains(body, "stored") != e.cfg.content {
			t.Fatal("redaction/offload", op)
		}
		logs.Reset()
		if ok, err := e.deliver(ctx); !ok || err != nil {
			t.Fatal(ok, err)
		}
		if !strings.Contains(logs.String(), op) || strings.Contains(logs.String(), private) != e.cfg.content {
			t.Fatal("incorrect payload visibility", op)
		}
		if _, err = e.objects.Read(ctx, "telemetry/"+tenant+"/"+ids[0]+".json", 2<<20); err == nil {
			t.Fatal("retained prompt")
		}
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	sums := map[string]int64{}
	for _, m := range data.ScopeMetrics[0].Metrics {
		if v, ok := m.Data.(metricdata.Sum[int64]); ok {
			for _, p := range v.DataPoints {
				sums[m.Name] += p.Value
			}
		}
	}
	if sums["dify.tokens.total"] != 24 || sums["dify.requests.total"] != 4 || sums["dify.errors.total"] != 1 || len(spans.Ended()) > 0 {
		t.Fatal(sums)
	}
}
