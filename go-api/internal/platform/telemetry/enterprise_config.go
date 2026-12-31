package telemetry

import (
	"cmp"
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	sdk "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	"golang.org/x/net/http/httpguts"
)

// Application telemetry uses its own destination and credentials, independent
// of the process-wide trace exporter and per-application trace configuration.
type enterpriseSettings struct {
	endpoint, protocol, service string
	headers                     map[string]string
	content                     bool
	sampling                    float64
}

var errEnterprise = errors.New("invalid enterprise telemetry configuration")

func enterpriseFlag(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "true", "yes", "on", "1", "t", "y":
		return true
	}
	return false
}

func enterpriseConfig(edition string) (*enterpriseSettings, error) {
	if edition != "ENTERPRISE" || !enterpriseFlag("ENTERPRISE_TELEMETRY_ENABLED") || enterpriseFlag("OTEL_SDK_DISABLED") {
		return nil, nil
	}
	cfg := &enterpriseSettings{
		service:  cmp.Or(os.Getenv("APPLICATION_NAME"), "langgenius/dify"),
		protocol: strings.ToLower(cmp.Or(os.Getenv("ENTERPRISE_OTLP_PROTOCOL"), "http")),
		endpoint: strings.TrimRight(strings.TrimSpace(os.Getenv("ENTERPRISE_OTLP_ENDPOINT")), "/"),
		content:  enterpriseFlag("ENTERPRISE_INCLUDE_CONTENT"),
		headers:  map[string]string{},
	}
	rate, err := strconv.ParseFloat(cmp.Or(strings.TrimSpace(os.Getenv("ENTERPRISE_OTEL_SAMPLING_RATE")), "1"), 64)
	if err != nil || math.IsNaN(rate) || rate < 0 || rate > 1 {
		return nil, errEnterprise
	}
	cfg.sampling = rate
	switch cfg.protocol {
	case "http":
		cfg.endpoint = cmp.Or(cfg.endpoint, "http://localhost:4318")
	case "grpc":
		cfg.endpoint = cmp.Or(cfg.endpoint, "http://localhost:4317")
		if !strings.Contains(cfg.endpoint, "://") {
			cfg.endpoint = "http://" + cfg.endpoint
		}
	default:
		return nil, errEnterprise
	}
	if u, err := endpoint(cfg.endpoint); err != nil || cfg.protocol == "grpc" && u.Path != "" {
		return nil, errEnterprise
	}
	for _, h := range strings.Split(os.Getenv("ENTERPRISE_OTLP_HEADERS"), ",") {
		if strings.TrimSpace(h) == "" {
			continue
		}
		name, value, ok := strings.Cut(h, "=")
		name = strings.ToLower(strings.TrimSpace(name))
		value, _, _ = strings.Cut(value, ";")
		decoded, err := url.QueryUnescape(strings.TrimSpace(value))
		if !ok || err != nil || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(decoded) {
			return nil, errEnterprise
		}
		cfg.headers[name] = decoded
	}
	if key := os.Getenv("ENTERPRISE_OTLP_API_KEY"); key != "" {
		if !httpguts.ValidHeaderFieldValue(key) {
			return nil, errEnterprise
		}
		cfg.headers["authorization"] = "Bearer " + key
	}
	return cfg, nil
}

// Collector error bodies may contain telemetry attributes or credentials.
type safeMetrics struct{ sdk.Exporter }

func (m safeMetrics) Export(ctx context.Context, data *metricdata.ResourceMetrics) error {
	if err := m.Exporter.Export(ctx, data); err != nil {
		return errors.New("enterprise metric export failed")
	}
	return nil
}

func (c enterpriseSettings) resource() *resource.Resource {
	host, _ := os.Hostname()
	return resource.NewSchemaless(attribute.String("service.name", c.service), attribute.String("host.name", host))
}

func collectorHTTP(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (c enterpriseSettings) meter(ctx context.Context) (*sdk.MeterProvider, error) {
	const timeout = 5 * time.Second
	var exporter sdk.Exporter
	var err error
	if c.protocol == "grpc" {
		exporter, err = otlpmetricgrpc.New(ctx, otlpmetricgrpc.WithEndpointURL(c.endpoint), otlpmetricgrpc.WithHeaders(c.headers), otlpmetricgrpc.WithTimeout(timeout))
	} else {
		client := collectorHTTP(timeout)
		exporter, err = otlpmetrichttp.New(ctx, otlpmetrichttp.WithEndpointURL(c.endpoint+"/v1/metrics"), otlpmetrichttp.WithHTTPClient(client), otlpmetrichttp.WithHeaders(c.headers), otlpmetrichttp.WithTimeout(timeout))
	}
	if err != nil {
		return nil, errEnterprise
	}
	reader := sdk.NewPeriodicReader(safeMetrics{exporter}, sdk.WithInterval(time.Minute), sdk.WithTimeout(timeout))
	return sdk.NewMeterProvider(sdk.WithResource(c.resource()), sdk.WithReader(reader)), nil
}
