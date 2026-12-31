package telemetry

import (
	"context"
	"encoding/hex"
	"net/http/httptest"
	"testing"
	"time"

	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestAppSpanContinuity(t *testing.T) {
	traceEnv(t)
	ctx := t.Context()
	c := collector{received: make(chan packet, 5)}
	srv := httptest.NewTLSServer(c)
	defer srv.Close()
	cfg := FromEnv("test")
	cfg.Delay = time.Hour
	op := Operation{Scope: Scope{Tenant: "tenant", App: "app"}, Run: "workflow-1", Message: "message-2", Mode: "advanced-chat"}
	// Each worker constructs its own application tracer and flushes on exit.
	run := func(status, id string) {
		a := applicationExporter(func(_ context.Context, key Scope) (Destination, error) {
			if key != op.Scope {
				t.Error("wrong owner")
			}
			return Destination{Endpoint: srv.URL}, nil
		}, time.Second)
		a.transport = srv.Client().Transport
		apps := sdk.NewTracerProvider(sdk.WithIDGenerator(executionGenerator{}), sdk.WithSpanProcessor(processor(cfg, a)))
		p := Provider{apps: apps, appTracer: apps.Tracer("test"), shutdown: 3 * time.Second}
		parent, root := p.Start(ctx, "workflow.run", op)
		node := op
		node.Node, node.Execution = "node", id
		_, child := p.Start(parent, "workflow.node", node)
		child.End(Outcome{Status: "succeeded"})
		root.End(Outcome{Status: status, Total: 15})
		p.Close()
	}
	run("paused", "node-3")
	run("succeeded", "node-4")
	const message = "1ec9fd78d216d5bf"
	const workflow = "542e04cbe04981de"
	for pass, want := range []int{1, 3} {
		_, spans := c.read(t)
		if len(spans) != want {
			t.Fatal(pass, len(spans))
		}
		seen := map[string]bool{}
		for _, span := range spans {
			if seen[span.Name] {
				t.Fatal("duplicate", span.Name)
			}
			seen[span.Name] = true
			if hex.EncodeToString(span.TraceId) != "e3b10d8a8edf090156eb8b25223ab458" {
				t.Fatal(span.TraceId)
			}
			id, parent := hex.EncodeToString(span.SpanId), hex.EncodeToString(span.ParentSpanId)
			var total int64
			for _, attr := range span.Attributes {
				if attr.Key == "dify.usage.total_tokens" {
					total = attr.Value.GetIntValue()
				}
			}
			switch span.Name {
			case "message":
				if id != message || parent != "" || total != 0 {
					t.Error("message", id, parent, total)
				}
			case "workflow":
				if id != workflow || parent != message || total != 15 {
					t.Error("run", id, parent, total)
				}
			case "workflow.node":
				if parent != workflow || (id == "cda806c92131e3db") != (pass == 0) {
					t.Error("node", id, parent)
				}
			default:
				t.Fatal(span.Name)
			}
		}
	}
}

func TestAppSpanLateActivity(t *testing.T) {
	ctx := t.Context()
	sys, app := tracetest.NewSpanRecorder(), tracetest.NewSpanRecorder()
	system := sdk.NewTracerProvider(sdk.WithSpanProcessor(sys))
	vendor := sdk.NewTracerProvider(sdk.WithIDGenerator(executionGenerator{}), sdk.WithSpanProcessor(app))
	defer func() { _ = system.Shutdown(ctx) }()
	defer func() { _ = vendor.Shutdown(ctx) }()
	p := Provider{appTracer: vendor.Tracer("app"), tracer: system.Tracer("system")}
	o := Operation{Scope: Scope{Tenant: "tenant", App: "app"}, Message: "message-2", Trace: "reply-中文"}
	_, message := p.Start(ctx, "chat.generate", o)
	message.End(Outcome{Status: "succeeded"})
	p.Activity(ctx, "tool", o)
	p.Activity(ctx, "tool", o)
	o.SkipApplication = true
	p.Activity(ctx, "hidden", o)
	spans := app.Ended()
	if len(sys.Ended()) != 1 || len(spans) != 3 || spans[0].Name() != "message" {
		t.Fatal("wrong sink or count")
	}
	for _, s := range spans[1:] {
		if s.Name() != "tool" || s.SpanContext().TraceID().String() != "fd981ad87fc2ec17a6f51109e2fcd3a4" || s.Parent().SpanID() != spans[0].SpanContext().SpanID() {
			t.Fatal("lost parent")
		}
	}
	if spans[1].SpanContext().SpanID() == spans[2].SpanContext().SpanID() {
		t.Fatal("collapsed two calls")
	}
}
