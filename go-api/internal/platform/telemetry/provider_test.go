package telemetry

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	otlp "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	spanpb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

type packet struct {
	endpoint, auth string
	traces         *otlp.ExportTraceServiceRequest
}

type collector struct {
	otlp.UnimplementedTraceServiceServer
	received chan packet
}

func (c collector) Export(ctx context.Context, r *otlp.ExportTraceServiceRequest) (*otlp.ExportTraceServiceResponse, error) {
	c.received <- packet{auth: strings.Join(metadata.ValueFromIncomingContext(ctx, "authorization"), ","), traces: r}
	return &otlp.ExportTraceServiceResponse{}, nil
}

func (c collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	traces := &otlp.ExportTraceServiceRequest{}
	if err != nil || proto.Unmarshal(data, traces) != nil || r.Header.Get("Content-Type") != "application/x-protobuf" {
		w.WriteHeader(400)
		return
	}
	c.received <- packet{endpoint: r.URL.Path, auth: r.Header.Get("Authorization"), traces: traces}
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(200)
}

func (c collector) read(t *testing.T) (packet, []*spanpb.Span) {
	t.Helper()
	select {
	case p := <-c.received:
		var spans []*spanpb.Span
		for _, rs := range p.traces.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				spans = append(spans, ss.Spans...)
			}
		}
		return p, spans
	case <-time.After(2 * time.Second):
		t.Fatal("missing OTLP export")
	}
	return packet{}, nil
}

func traceEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"OTEL_EXPORTER_OTLP_TRACES_PROTOCOL", "OTEL_EXPORTER_OTLP_PROTOCOL", "OTLP_API_KEY", "OTEL_SERVICE_NAME", "OTLP_TRACE_ENDPOINT", "OTEL_EXPORTER_OTLP_ENDPOINT", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "OTEL_SDK_DISABLED", "OTEL_EXPORTER_OTLP_COMPRESSION", "OTEL_EXPORTER_OTLP_TRACES_COMPRESSION", "OTEL_EXPORTER_OTLP_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_HEADERS"} {
		t.Setenv(k, "")
	}
	t.Setenv("ENABLE_OTEL", "true")
	t.Setenv("OTEL_SAMPLING_RATE", "1")
	t.Setenv("OTLP_API_KEY", "deployment-only")
}

func TestTraceExport(t *testing.T) {
	traceEnv(t)
	for _, protocol := range []string{"http", "http/protobuf", "grpc"} {
		t.Run(protocol, func(t *testing.T) {
			c := collector{received: make(chan packet, 4)}
			path := "/collector/v1/traces"
			if protocol == "grpc" {
				l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				server := grpc.NewServer()
				defer server.Stop()
				otlp.RegisterTraceServiceServer(server, c)
				go func() { _ = server.Serve(l) }()
				t.Setenv("OTLP_BASE_ENDPOINT", "http://"+l.Addr().String())
				path = ""
			} else {
				srv := httptest.NewServer(c)
				defer srv.Close()
				if protocol == "http" {
					t.Setenv("OTLP_BASE_ENDPOINT", srv.URL+"/collector/")
				} else {
					path = "/specific/traces"
					t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", srv.URL+path)
				}
			}
			t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", protocol)
			p, err := New(t.Context(), FromEnv("dify-api"), nil)
			if err != nil {
				t.Fatal(err)
			}
			mux := http.NewServeMux()
			mux.HandleFunc("GET /api/form/{token}", func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(TraceParent(r.Context()), "00-00112233445566778899aabbccddeeff-") {
					t.Error("traceparent missing")
				}
				w.WriteHeader(502)
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, "private-output")
			})
			req := httptest.NewRequest("GET", "/api/form/private-link?private-query=1", strings.NewReader("private-input"))
			req.Header.Set("Traceparent", "00-00112233445566778899aabbccddeeff-0123456789abcdef-01")
			req.Header.Set("Authorization", "Bearer private-credential")
			req.Header.Set("Baggage", "private-baggage")
			res := httptest.NewRecorder()
			p.HTTP(mux).ServeHTTP(res, req)
			p.Close()
			if res.Code != 502 || !res.Flushed || res.Body.String() != "private-output" {
				t.Fatal(res)
			}
			pkt, spans := c.read(t)
			if pkt.auth != "Bearer deployment-only" || pkt.endpoint != path || len(spans) != 1 {
				t.Fatal(pkt.endpoint, len(spans))
			}
			s := spans[0]
			if s.Name != "GET /api/form/{token}" || hex.EncodeToString(s.TraceId) != "00112233445566778899aabbccddeeff" || hex.EncodeToString(s.ParentSpanId) != "0123456789abcdef" || s.Status.GetCode() != spanpb.Status_STATUS_CODE_ERROR {
				t.Fatal(s)
			}
			raw, _ := proto.Marshal(pkt.traces)
			if bytes.Contains(raw, []byte("private-")) || bytes.Contains(raw, []byte("deployment-only")) || !bytes.Contains(raw, []byte("dify-api")) {
				t.Fatal("unexpected OTLP attributes or resource")
			}
		})
	}
}

func TestDisabledTracing(t *testing.T) {
	traceEnv(t)
	t.Setenv("ENABLE_OTEL", "false")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "https://example.invalid")
	p, err := New(t.Context(), FromEnv("dify-api"), nil)
	if err != nil || p != nil {
		t.Fatal(err)
	}
	p.Close()
	t.Setenv("ENABLE_OTEL", "true")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "https://credential@example.invalid?private")
	if _, err := New(t.Context(), FromEnv("dify-api"), nil); err != errConfig {
		t.Fatal(err)
	}
}
