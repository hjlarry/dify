package telemetry

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func testRecorder(t *testing.T) (*Enterprise, *tracetest.SpanRecorder, *sdk.ManualReader, *bytes.Buffer) {
	t.Helper()
	var log bytes.Buffer
	samples := tracetest.NewSpanRecorder()
	reader := sdk.NewManualReader()
	e := &Enterprise{
		logger: slog.New(slog.NewJSONHandler(&log, nil)), cfg: enterpriseSettings{sampling: 1},
		meter:  sdk.NewMeterProvider(sdk.WithReader(reader)),
		traces: sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(samples), sdktrace.WithIDGenerator(executionGenerator{})),
	}
	t.Cleanup(e.Close)
	if err := e.instruments(); err != nil {
		t.Fatal(err)
	}
	return e, samples, reader, &log
}

func TestEnterpriseWorkflowSignals(t *testing.T) {
	ctx := t.Context()
	e, samples, reader, logs := testRecorder(t)
	start := time.Unix(1777700002, 0)
	input, output := int64(37), int64(5)
	const text = "sensitive-workflow-content"
	summary := ExecutionSummary{Start: start, End: start.Add(3 * time.Second), Elapsed: .04, Status: "failed", Error: text,
		Usage: TokenUsage{Prompt: &input, Completion: &output, Total: 42}, Inputs: map[string]any{"sys.query": text}}
	node := NodeRecord{ExecutionSummary: summary, Execution: uuid.NewString(), Index: 1, Type: "llm", Node: "model", Title: "Answer", Process: map[string]any{"trace": text}}
	node.Usage.Model, node.Usage.Provider = "sample", "demo"
	w := WorkflowRecord{Scope: Scope{Tenant: uuid.NewString(), App: uuid.NewString()}, Workflow: uuid.NewString(), Run: uuid.NewString(), ExecutionSummary: summary,
		Trace: "external", Message: uuid.NewString(), Trigger: "app-run", Query: text, Nodes: []NodeRecord{node}}
	e.workflow(ctx, w, false)
	spans := samples.Ended()
	if len(spans) != 2 || spans[0].Name() != workflowRun || spans[1].Name() != nodeRun || spans[1].Parent().SpanID() != spans[0].SpanContext().SpanID() {
		t.Fatal("missing workflow-node link")
	}
	for _, s := range spans {
		for _, v := range s.Attributes() {
			if strings.Contains(v.Value.String(), text) || v.Key == "dify.trace_id" && v.Value.AsString() != "external" {
				t.Fatal("unexpected attribute", v.Key)
			}
		}
	}
	if strings.Contains(logs.String(), text) || !strings.Contains(logs.String(), "ref:workflow_run_id="+w.Run) || !strings.Contains(logs.String(), "ref:node_execution_id="+node.Execution) {
		t.Fatal("wrong default content policy")
	}
	w.Run = node.Execution
	w.Trace = ""
	e.cfg.content = true
	e.workflow(ctx, w, true)
	spans = samples.Ended()
	if len(spans) != 3 || spans[2].Parent().IsValid() || spans[2].Name() != draftRun || spans[2].SpanContext().TraceID().String() != strings.ReplaceAll(w.Run, "-", "") || !strings.Contains(logs.String(), text) {
		t.Fatal("draft must have its own trace")
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	sums := map[string]int64{}
	duration := map[string]float64{}
	for _, m := range rm.ScopeMetrics[0].Metrics {
		switch data := m.Data.(type) {
		case metricdata.Sum[int64]:
			for _, p := range data.DataPoints {
				name := m.Name
				if strings.HasPrefix(m.Name, "dify.tokens.") {
					op, _ := p.Attributes.Value(attribute.Key("operation_type"))
					if p.Attributes.Len() != 6 || op.AsString() == "" {
						t.Fatal("token labels", p.Attributes)
					}
					name += "." + op.AsString()
				}
				sums[name] += p.Value
			}
		case metricdata.Histogram[float64]:
			for _, p := range data.DataPoints {
				duration[m.Name] += p.Sum
			}
		}
	}
	if sums["dify.requests.total"] != 3 || sums["dify.errors.total"] != 3 || sums["dify.tokens.total.workflow"] != 42 || sums["dify.tokens.input.workflow"] != 37 || sums["dify.tokens.total.node_execution"] != 84 || sums["dify.tokens.output.node_execution"] != 10 || duration["dify.workflow.duration"] != 3 || duration["dify.node.duration"] != .08 {
		t.Fatal(sums, duration)
	}
}
