package telemetry

import (
	"context"
	"encoding/binary"
	"math"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// The Enterprise collector correlates late arrivals by the original run and
// node execution UUIDs. A parent may have completed in a different process.
type executionIDs struct {
	trace        trace.TraceID
	span, parent trace.SpanID
}

func executionSpanID(source string) (trace.SpanID, error) {
	id, err := uuid.Parse(source)
	if err != nil {
		return trace.SpanID{}, err
	}
	sid := trace.SpanID(id[8:])
	if !sid.IsValid() {
		sid[7] = 1
	}
	return sid, nil
}

func correlate(run, source, parent string, rate float64) (executionIDs, bool) {
	var ids executionIDs
	id, err := uuid.Parse(run)
	if err != nil || id == uuid.Nil {
		return ids, false
	}
	ids.trace = trace.TraceID(id)
	ids.span, err = executionSpanID(source)
	if err != nil {
		return ids, false
	}
	if parent != "" {
		// The Python exporter explicitly constructs a sampled remote parent.
		ids.parent, err = executionSpanID(parent)
		return ids, err == nil
	}
	// Python TraceIdRatioBased compares the low 64 bits against a rounded
	// bound. The Go SDK ratio sampler uses 63 bits, differing at boundaries.
	return ids, rate == 1 || binary.BigEndian.Uint64(id[8:]) < uint64(math.RoundToEven(rate*0x1p64))
}

type executionGenerator struct{}

func (key executionGenerator) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	ids := ctx.Value(key).(executionIDs)
	return ids.trace, ids.span
}
func (key executionGenerator) NewSpanID(ctx context.Context, _ trace.TraceID) trace.SpanID {
	return ctx.Value(key).(executionIDs).span
}

func (c enterpriseSettings) traces(ctx context.Context) (*sdk.TracerProvider, error) {
	const timeout = 5 * time.Second
	var exporter sdk.SpanExporter
	var err error
	switch c.protocol {
	case "grpc":
		exporter, err = otlptracegrpc.New(ctx, otlptracegrpc.WithEndpointURL(c.endpoint), otlptracegrpc.WithHeaders(c.headers), otlptracegrpc.WithTimeout(timeout))
	default:
		exporter, err = otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(c.endpoint+"/v1/traces"), otlptracehttp.WithHeaders(c.headers), otlptracehttp.WithTimeout(timeout), otlptracehttp.WithHTTPClient(collectorHTTP(timeout)))
	}
	if err != nil {
		return nil, errEnterprise
	}
	return sdk.NewTracerProvider(sdk.WithResource(c.resource()), sdk.WithIDGenerator(executionGenerator{}), sdk.WithSampler(sdk.AlwaysSample()), sdk.WithBatcher(sanitized{exporter}, sdk.WithExportTimeout(timeout))), nil
}

func (e *Enterprise) span(ctx context.Context, name, run, source, parent string, start, end time.Time, attrs []attribute.KeyValue) {
	ids, ok := correlate(run, source, parent, e.cfg.sampling)
	if !ok || e.traces == nil {
		return
	}
	ctx = context.WithValue(ctx, executionGenerator{}, ids)
	opts := []trace.SpanStartOption{trace.WithTimestamp(start), trace.WithAttributes(attrs...)}
	if ids.parent.IsValid() {
		ctx = trace.ContextWithRemoteSpanContext(ctx, trace.NewSpanContext(trace.SpanContextConfig{
			TraceID: ids.trace, SpanID: ids.parent, TraceFlags: trace.FlagsSampled,
		}))
	} else {
		opts = append(opts, trace.WithNewRoot())
	}
	_, span := e.traces.Tracer("dify.enterprise").Start(ctx, name, opts...)
	span.End(trace.WithTimestamp(end))
}
