package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Provider is process-local. A nil provider is a valid disabled recorder.
type Provider struct {
	retries           *applications
	tp, apps          *sdk.TracerProvider
	tracer, appTracer trace.Tracer
	shutdown          time.Duration
}

func deployment(ctx context.Context, c Config) (sdk.SpanExporter, error) {
	if _, err := endpoint(c.Endpoint); err != nil {
		return nil, err
	}
	switch c.Protocol {
	case "http", "http/protobuf":
		opts := []otlptracehttp.Option{otlptracehttp.WithEndpointURL(c.Endpoint), otlptracehttp.WithTimeout(c.Timeout)}
		if c.APIKey != "" {
			opts = append(opts, otlptracehttp.WithHeaders(map[string]string{"Authorization": "Bearer " + c.APIKey}))
		}
		return otlptracehttp.New(ctx, opts...)
	case "grpc":
		opts := []otlptracegrpc.Option{otlptracegrpc.WithEndpointURL(c.Endpoint), otlptracegrpc.WithTimeout(c.Timeout)}
		if c.APIKey != "" {
			opts = append(opts, otlptracegrpc.WithHeaders(map[string]string{"authorization": "Bearer " + c.APIKey}))
		}
		return otlptracegrpc.New(ctx, opts...)
	default:
		return nil, errConfig
	}
}

func processor(c Config, exporter sdk.SpanExporter) sdk.SpanProcessor {
	return sdk.NewBatchSpanProcessor(exporter, sdk.WithBatchTimeout(c.Delay), sdk.WithExportTimeout(c.Timeout), sdk.WithMaxExportBatchSize(c.Batch), sdk.WithMaxQueueSize(c.Capacity))
}

// Exporter failures must not propagate request bodies, upstream URLs, keys
// or a remote error payload into SDK error handlers.
type sanitized struct{ sdk.SpanExporter }

func (e sanitized) ExportSpans(ctx context.Context, spans []sdk.ReadOnlySpan) error {
	if err := e.SpanExporter.ExportSpans(ctx, spans); err != nil {
		return errExport
	}
	return nil
}

func New(ctx context.Context, c Config, resolve Resolve) (*Provider, error) {
	if c.Disabled || (!c.Enabled && resolve == nil) {
		return nil, nil
	}
	if c.Capacity <= 0 || c.Batch <= 0 || c.Delay <= 0 || c.Timeout <= 0 {
		return nil, errConfig
	}
	p := &Provider{shutdown: c.Timeout}
	r := resource.NewSchemaless(attribute.String("service.name", c.Service), attribute.String("service.version", c.Version))
	if c.Enabled {
		e, err := deployment(ctx, c)
		if err != nil {
			return nil, errConfig
		}
		p.tp = sdk.NewTracerProvider(sdk.WithResource(r), sdk.WithSampler(sdk.ParentBased(sdk.TraceIDRatioBased(c.Sample))), sdk.WithSpanProcessor(processor(c, sanitized{e})))
		p.tracer = p.tp.Tracer("dify.go-api")
	}
	if resolve != nil {
		apps := applicationExporter(resolve, c.Timeout)
		apps.queue, apps.attempts = c.RetryQueue, c.MaxAttempts
		if apps.queue.Cache != nil {
			p.retries = &apps
		}
		p.apps = sdk.NewTracerProvider(sdk.WithResource(r), sdk.WithIDGenerator(executionGenerator{}), sdk.WithSampler(sdk.AlwaysSample()), sdk.WithSpanProcessor(processor(c, apps)))
		p.appTracer = p.apps.Tracer("dify.app")
	}
	return p, nil
}

func (p *Provider) Close() {
	if p == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.shutdown)
	defer cancel()
	for _, tp := range []*sdk.TracerProvider{p.tp, p.apps} {
		if tp == nil {
			continue
		}
		if err := tp.Shutdown(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Warn("OTLP shutdown incomplete")
		}
	}
}
