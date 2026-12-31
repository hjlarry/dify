package telemetry

import (
	"bytes"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	otlp "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
)

func TestEnterpriseSampling(t *testing.T) {
	enableEnterprise(t, "http", "http://localhost:4318")
	for _, rate := range []string{"nan", "-0.1", "abc", "1.1"} {
		t.Setenv("ENTERPRISE_OTEL_SAMPLING_RATE", rate)
		if cfg, err := enterpriseConfig("ENTERPRISE"); err == nil || cfg != nil {
			t.Fatal(rate)
		}
	}
	const high = "035d2487-baef-8d11-8000-000000000000"
	const low = "035d2487-baef-8d11-7fff-ffffffffffff"
	const zero = "035d2487-baef-8d11-0000-000000000000"
	for _, c := range []struct {
		root, span, parent string
		rate               float64
		keep               bool
	}{
		{low, low, "", .5, true}, {high, high, "", .5, false},
		{low, zero, "", 0, false}, {high, high, "", 1, true},
		{high, low, zero, 0, true}, {high, zero, low, 0, true},
		{high, "bad", "", 1, false}, {"bad", low, "", 1, false},
		{low, zero, "bad", 1, false}, {uuid.Nil.String(), low, "", 1, false},
	} {
		got, ok := correlate(c.root, c.span, c.parent, c.rate)
		if ok != c.keep || ok && ((c.span == zero && got.span.String() != "0000000000000001") || (c.parent == zero && got.parent.String() != "0000000000000001")) {
			t.Fatal(c, got)
		}
	}
}

func TestEnterpriseTraceExport(t *testing.T) {
	traceEnv(t)
	for _, protocol := range []string{"http", "grpc"} {
		t.Run(protocol, func(t *testing.T) {
			c := collector{received: make(chan packet, 4)}
			path := "/prefix/v1/traces"
			if protocol == "http" {
				srv := httptest.NewServer(c)
				t.Cleanup(srv.Close)
				enableEnterprise(t, protocol, srv.URL+"/prefix/")
			} else {
				lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				server := grpc.NewServer()
				otlp.RegisterTraceServiceServer(server, c)
				go func() { _ = server.Serve(lis) }()
				t.Cleanup(server.Stop)
				enableEnterprise(t, protocol, lis.Addr().String())
				path = ""
			}
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "Authorization=other")
			t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "http://127.0.0.1:1")
			cfg, err := enterpriseConfig("ENTERPRISE")
			if err != nil {
				t.Fatal(err)
			}
			provider, err := cfg.traces(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			worker := &Enterprise{cfg: *cfg, traces: provider}
			ctx := trace.ContextWithRemoteSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID(uuid.New()), SpanID: trace.SpanID{42}}))
			start := time.Unix(1752100000, 123000)
			end := start.Add(215 * time.Millisecond)
			run, node, child, inner, draft := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
			cases := []struct {
				root, id, parent uuid.UUID
				name             string
			}{
				{run, inner, child, "inner"}, {run, child, node, "child"},
				{run, node, run, "tool"}, {run, run, uuid.Nil, "root"}, {draft, draft, uuid.Nil, "draft"},
			}
			for _, v := range cases {
				parent := ""
				if v.parent != uuid.Nil {
					parent = v.parent.String()
				}
				worker.span(ctx, v.name, v.root.String(), v.id.String(), parent, start, end, []attribute.KeyValue{attribute.String("dify.tenant_id", "tenant")})
			}
			if err = provider.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			packet, spans := c.read(t)
			if packet.endpoint != path || packet.auth != "Bearer local" || len(spans) != len(cases) {
				t.Fatal(packet.endpoint, len(spans))
			}
			for i, s := range spans {
				v := cases[i]
				var parent []byte
				if v.parent != uuid.Nil {
					parent = v.parent[8:]
				}
				if s.Name != v.name || !bytes.Equal(s.TraceId, v.root[:]) || !bytes.Equal(s.SpanId, v.id[8:]) || !bytes.Equal(s.ParentSpanId, parent) || s.StartTimeUnixNano != uint64(start.UnixNano()) || s.EndTimeUnixNano != uint64(end.UnixNano()) || len(s.Attributes) != 1 {
					t.Fatal(v, s)
				}
			}
		})
	}
}
