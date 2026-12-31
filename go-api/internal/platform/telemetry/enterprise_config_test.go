package telemetry

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	collect "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
)

func enableEnterprise(t *testing.T, protocol, target string) {
	t.Helper()
	t.Setenv("OTEL_SDK_DISABLED", "false")
	t.Setenv("ENTERPRISE_TELEMETRY_ENABLED", "true")
	t.Setenv("ENTERPRISE_OTLP_PROTOCOL", protocol)
	t.Setenv("ENTERPRISE_OTLP_ENDPOINT", target)
	t.Setenv("ENTERPRISE_OTLP_HEADERS", "Authorization=old,x-label=demo%2Ftest")
	t.Setenv("ENTERPRISE_OTLP_API_KEY", "local")
	t.Setenv("APPLICATION_NAME", "instance")
	t.Setenv("ENTERPRISE_INCLUDE_CONTENT", "false")
	t.Setenv("ENTERPRISE_OTEL_SAMPLING_RATE", "")
}

func TestEnterpriseMetricSettings(t *testing.T) {
	enableEnterprise(t, "http", "http://localhost:4318/")
	for _, edition := range []string{"CLOUD", "COMMUNITY", ""} {
		if c, err := enterpriseConfig(edition); err != nil || c != nil {
			t.Fatal(edition, err)
		}
	}
	t.Setenv("ENTERPRISE_TELEMETRY_ENABLED", "")
	if c, err := enterpriseConfig("ENTERPRISE"); err != nil || c != nil {
		t.Fatal("implicit enablement")
	}
	t.Setenv("ENTERPRISE_TELEMETRY_ENABLED", "true")
	for key, value := range map[string]string{"ENTERPRISE_OTLP_PROTOCOL": "mqtt", "ENTERPRISE_OTLP_ENDPOINT": "https://user:pass@collector.example", "ENTERPRISE_OTLP_HEADERS": "k=x%0d%0abad", "ENTERPRISE_OTLP_API_KEY": "a\nb"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, value)
			if c, err := enterpriseConfig("ENTERPRISE"); err != errEnterprise || c != nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
	t.Setenv("OTEL_SDK_DISABLED", "true")
	if c, err := enterpriseConfig("ENTERPRISE"); err != nil || c != nil {
		t.Fatal("SDK disable ignored")
	}
}

type metricCollector struct {
	collect.UnimplementedMetricsServiceServer
	packets chan *collect.ExportMetricsServiceRequest
	t       *testing.T
}

func (c metricCollector) Export(ctx context.Context, r *collect.ExportMetricsServiceRequest) (*collect.ExportMetricsServiceResponse, error) {
	if strings.Join(metadata.ValueFromIncomingContext(ctx, "authorization"), ",") != "Bearer local" ||
		strings.Join(metadata.ValueFromIncomingContext(ctx, "x-label"), ",") != "demo/test" ||
		len(metadata.ValueFromIncomingContext(ctx, "x-global")) != 0 {
		c.t.Error("unexpected gRPC headers")
	}
	c.packets <- r
	return &collect.ExportMetricsServiceResponse{}, nil
}

func (c metricCollector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/prefix/v1/metrics" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" ||
		r.Header.Get("X-Label") != "demo/test" || r.Header.Get("X-Global") != "" {
		c.t.Error("unexpected metric destination or headers")
	}
	body, err := io.ReadAll(r.Body)
	req := new(collect.ExportMetricsServiceRequest)
	if err != nil || proto.Unmarshal(body, req) != nil {
		c.t.Error("invalid OTLP metric")
		w.WriteHeader(400)
		return
	}
	c.packets <- req
	w.Header().Set("Content-Type", "application/x-protobuf")
	w.WriteHeader(200)
}

func (c metricCollector) start(protocol string) {
	t := c.t
	if protocol == "grpc" {
		lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		server := grpc.NewServer()
		collect.RegisterMetricsServiceServer(server, c)
		go func() { _ = server.Serve(lis) }()
		t.Cleanup(server.Stop)
		enableEnterprise(t, protocol, lis.Addr().String())
	} else {
		server := httptest.NewServer(c)
		t.Cleanup(server.Close)
		enableEnterprise(t, protocol, server.URL+"/prefix/")
	}
}

func TestEnterpriseMetricProtocol(t *testing.T) {
	for _, protocol := range []string{"http", "grpc"} {
		t.Run(protocol, func(t *testing.T) {
			t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "x-global=hidden")
			t.Setenv("OTEL_EXPORTER_OTLP_METRICS_ENDPOINT", "http://127.0.0.1:1")
			collector := metricCollector{t: t, packets: make(chan *collect.ExportMetricsServiceRequest, 3)}
			collector.start(protocol)
			cfg, err := enterpriseConfig("ENTERPRISE")
			if err != nil || cfg.content {
				t.Fatal(err)
			}
			provider, err := cfg.meter(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			counter, err := provider.Meter("dify.enterprise").Int64Counter("dify.app.created.total")
			if err != nil {
				t.Fatal(err)
			}
			counter.Add(t.Context(), 2)
			if err = provider.Shutdown(t.Context()); err != nil {
				t.Fatal(err)
			}
			select {
			case packet := <-collector.packets:
				rm := packet.ResourceMetrics[0]
				attrs := map[string]string{}
				for _, kv := range rm.Resource.Attributes {
					attrs[kv.Key] = kv.Value.GetStringValue()
				}
				if attrs["service.name"] != "instance" || attrs["host.name"] == "" || rm.ScopeMetrics[0].Metrics[0].GetSum().DataPoints[0].GetAsInt() != 2 {
					t.Fatal("incorrect resource or sample")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("missing export")
			}
		})
	}
}
