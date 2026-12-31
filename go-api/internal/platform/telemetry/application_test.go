package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sdk "go.opentelemetry.io/otel/sdk/trace"
)

func TestApplicationExportIsolation(t *testing.T) {
	traceEnv(t)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "system-only=secret-deployment,authorization=private-system")
	c := collector{received: make(chan packet, 6)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("system-only") != "" {
			t.Error("deployment header forwarded")
		}
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
			return
		}
		c.ServeHTTP(w, r)
	}))
	defer srv.Close()
	var lookups int
	lookup := func(ctx context.Context, key Scope) (Destination, error) {
		lookups++
		if key.Tenant != "tenant" {
			t.Error(key)
		}
		if key.App == "disabled" {
			return Destination{}, nil
		}
		d := Destination{Endpoint: srv.URL + "/" + key.App, Headers: map[string]string{"Authorization": "only-" + key.App}}
		if key.App == "rotated" {
			d.Updated = time.Now().Add(time.Hour)
		}
		return d, nil
	}
	exporter := applicationExporter(lookup, time.Second)
	exporter.transport = srv.Client().Transport
	cfg := FromEnv("dify-worker")
	cfg.Delay = time.Hour
	tp := sdk.NewTracerProvider(sdk.WithSpanProcessor(processor(cfg, exporter)))
	p := &Provider{appTracer: tp.Tracer("dify.app"), apps: tp, shutdown: 5 * time.Second}
	ctx := t.Context()
	for _, app := range []string{"first", "second", "disabled", "rotated"} {
		o := Operation{Scope: Scope{Tenant: "tenant", App: app}, Run: "run-" + app}
		parent, root := p.Start(ctx, "workflow.run", o)
		o.Node = "node-" + app
		_, node := p.Start(parent, "workflow.node", o)
		node.End(Outcome{Status: "succeeded"})
		root.End(Outcome{Status: "succeeded", Input: 2, Output: 3, Total: 5})
	}
	p.Close()
	if lookups != 4 || len(c.received) != 2 {
		t.Fatal(lookups, len(c.received))
	}
	seen := map[string]bool{}
	for range 2 {
		pkt, spans := c.read(t)
		app := strings.TrimPrefix(pkt.endpoint, "/")
		if (app != "first" && app != "second") || seen[app] || len(spans) != 2 || pkt.auth != "only-"+app {
			t.Fatal(app, len(spans))
		}
		seen[app] = true
		if string(spans[0].ParentSpanId) != string(spans[1].SpanId) || string(spans[0].TraceId) != string(spans[1].TraceId) || len(spans[1].ParentSpanId) != 0 {
			t.Fatal("invalid app trace tree")
		}
		for _, s := range spans {
			for _, a := range s.Attributes {
				if a.Key == "dify.app.id" && a.Value.GetStringValue() != app {
					t.Fatal("mixed destination")
				}
			}
		}
	}
}

func TestApplicationExportRejectsRedirect(t *testing.T) {
	traceEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/source" {
			t.Error("followed a redirect")
			return
		}
		http.Redirect(w, r, "/target", http.StatusTemporaryRedirect)
	}))
	defer srv.Close()
	a := applicationExporter(nil, time.Second)
	a.transport = srv.Client().Transport
	// Exercise the actual exporter with a non-empty batch.
	tp := sdk.NewTracerProvider()
	defer func() { _ = tp.Shutdown(t.Context()) }()
	_, span := tp.Tracer("test").Start(t.Context(), "node")
	span.End()
	s, ok := span.(sdk.ReadOnlySpan)
	if !ok {
		t.Fatal("missing recorded span")
	}
	if err := a.send(t.Context(), Scope{}, Destination{Endpoint: srv.URL + "/source"}, []sdk.ReadOnlySpan{s}); err == nil {
		t.Fatal("redirect accepted")
	}
}
