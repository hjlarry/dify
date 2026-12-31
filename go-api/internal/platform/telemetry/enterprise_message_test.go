package telemetry

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestEnterpriseMessageSignals(t *testing.T) {
	ctx := t.Context()
	e, spans, reader, logs := testRecorder(t)
	scope := Scope{Tenant: uuid.NewString(), App: uuid.NewString()}
	const secret = "private-message"
	input, output := int64(3), int64(9)
	source := MessageRecord{Scope: scope, ID: uuid.NewString(), Conversation: uuid.NewString(), Mode: "advanced-chat", EndUser: uuid.NewString(), Run: uuid.NewString(),
		Source: "api", Status: "normal", Start: time.Unix(7, 0), End: time.Unix(10, 0), Inputs: []any{secret}, Answer: secret,
		Usage: TokenUsage{Model: "mock", Provider: "demo", Prompt: &input, Completion: &output, Total: 12}}
	e.ReadMessage = func(ctx context.Context, s Scope, id string) (MessageRecord, error) {
		if id != source.ID || s != scope {
			t.Fatal("foreign source")
		}
		return source, nil
	}
	v := enterpriseEvent{ID: uuid.NewString(), Name: messageRun, Tenant: scope.Tenant, App: scope.App, Feedback: Feedback{Message: source.ID}, Trace: "external"}
	if !v.valid(v.ID) {
		t.Fatal("valid event rejected")
	}
	emit, err := e.prepare(ctx, v)
	if err != nil {
		t.Fatal(err)
	}
	emit(ctx)
	source.FirstToken = new(float64)
	source.Status, source.Error = "error", secret
	e.message(ctx, source, "")
	if strings.Contains(logs.String(), secret) || !strings.Contains(logs.String(), "ref:message_id="+source.ID) || !strings.Contains(logs.String(), strings.ReplaceAll(source.Run, "-", "")) || len(spans.Ended()) > 0 {
		t.Fatal("invalid content, correlation or trace emission")
	}
	var data metricdata.ResourceMetrics
	if err = reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	counters := map[string]int64{}
	samples := map[string]uint64{}
	for _, m := range data.ScopeMetrics[0].Metrics {
		switch x := m.Data.(type) {
		case metricdata.Sum[int64]:
			for _, p := range x.DataPoints {
				counters[m.Name] += p.Value
			}
		case metricdata.Histogram[float64]:
			for _, p := range x.DataPoints {
				samples[m.Name] += p.Count
			}
		}
	}
	if counters["dify.requests.total"] != 2 || counters["dify.errors.total"] != 1 || counters["dify.tokens.total"] != 24 || counters["dify.tokens.output"] != 18 || samples["dify.message.duration"] != 2 || samples["dify.message.time_to_first_token"] != 1 {
		t.Fatal(counters, samples)
	}
	e.cfg.content = true
	e.message(ctx, source, "")
	if !strings.Contains(logs.String(), secret) {
		t.Fatal("opt-in content not emitted")
	}
}
