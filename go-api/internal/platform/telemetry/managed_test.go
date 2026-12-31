package telemetry

import (
	"testing"

	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestManagedTraceKeepsSystemSpans(t *testing.T) {
	system, app := tracetest.NewSpanRecorder(), tracetest.NewSpanRecorder()
	platform := sdk.NewTracerProvider(sdk.WithSpanProcessor(system))
	vendor := sdk.NewTracerProvider(sdk.WithSpanProcessor(app))
	defer func() { _ = platform.Shutdown(t.Context()) }()
	defer func() { _ = vendor.Shutdown(t.Context()) }()
	p := &Provider{tracer: platform.Tracer("platform"), appTracer: vendor.Tracer("app")}
	op := Operation{Scope: Scope{Tenant: "tenant", App: "app"}, SkipApplication: true}
	ctx, root := p.Start(t.Context(), "workflow.run", op)
	_, child := p.Start(ctx, "workflow.node", op)
	child.End(Outcome{})
	root.End(Outcome{})
	op.SkipApplication = false
	_, other := p.Start(t.Context(), "chat.generate", op)
	other.End(Outcome{})
	spans := system.Ended()
	if len(spans) != 3 || spans[0].Parent().SpanID() != spans[1].SpanContext().SpanID() {
		t.Fatal("system trace lost")
	}
	if got := app.Ended(); len(got) != 1 || got[0].Name() != "chat.generate" {
		t.Fatal("duplicate or missing application spans")
	}
}
