package telemetry

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	sdk "go.opentelemetry.io/otel/sdk/trace"
	otlp "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

// A Scope is populated from authenticated application or worker state.
type Scope struct{ Tenant, App string }
type Destination struct {
	Endpoint, Provider string
	Headers            map[string]string
	Updated            time.Time
}
type Resolve func(context.Context, Scope) (Destination, error)

type applications struct {
	queue     db.DeliveryQueue
	attempts  int
	resolve   Resolve
	transport http.RoundTripper
	timeout   time.Duration
}

func applicationExporter(resolve Resolve, timeout time.Duration) applications {
	return applications{resolve: resolve, transport: outbound.NewClient(timeout).Transport, timeout: timeout}
}

func (a applications) Shutdown(context.Context) error {
	if t, ok := a.transport.(interface{ CloseIdleConnections() }); ok {
		t.CloseIdleConnections()
	}
	return nil
}

// Resolve at batch delivery, outside request/worker transactions. A tenant
// that has disabled tracing or rotated credentials cannot receive stale data.
func (a applications) ExportSpans(ctx context.Context, spans []sdk.ReadOnlySpan) error {
	groups := map[Scope][]sdk.ReadOnlySpan{}
	for _, span := range spans {
		var key Scope
		var paused bool
		for _, attr := range span.Attributes() {
			switch attr.Key {
			case "dify.status":
				paused = attr.Value.AsString() == "paused"
			case "dify.tenant.id":
				key.Tenant = attr.Value.AsString()
			case "dify.app.id":
				key.App = attr.Value.AsString()
			}
		}
		if !paused && key.App != "" && key.Tenant != "" {
			groups[key] = append(groups[key], span)
		}
	}
	var failure error
	for key, batch := range groups {
		if err := ctx.Err(); err != nil {
			return err
		}
		dest, err := a.resolve(ctx, key)
		if err != nil {
			failure = errExport
			continue
		}
		if dest.Endpoint == "" {
			continue
		}
		eligible := batch[:0]
		for _, s := range batch {
			if !s.StartTime().Before(dest.Updated) {
				eligible = append(eligible, s)
			}
		}
		if len(eligible) > 0 && a.send(ctx, key, dest, eligible) != nil {
			failure = errExport
		}
	}
	return failure
}

func (a applications) send(ctx context.Context, scope Scope, d Destination, spans []sdk.ReadOnlySpan) error {
	exp, err := otlptrace.New(ctx, batchClient{applications: a, scope: scope, dest: d})
	if err != nil {
		return errExport
	}
	err = exp.ExportSpans(ctx, spans)
	return errors.Join(err, exp.Shutdown(ctx))
}

// Let the official SDK map spans to OTLP. Own the request so a retryable
// response can be distinguished from an ambiguous write.
type batchClient struct {
	scope Scope
	applications
	dest Destination
}

func (c batchClient) Start(context.Context) error {
	_, err := endpoint(c.dest.Endpoint)
	return err
}

// The batch borrows its transport. applications.Shutdown owns it.
func (c batchClient) Stop(ctx context.Context) error { return ctx.Err() }

func (a applications) post(ctx context.Context, d Destination, body []byte) DeliveryOutcome {
	client := &http.Client{Timeout: a.timeout, Transport: a.transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return SendTrace(ctx, client, d.Provider, d, body)
}

func (c batchClient) UploadTraces(ctx context.Context, spans []*tracepb.ResourceSpans) error {
	body, err := proto.Marshal(&otlp.ExportTraceServiceRequest{ResourceSpans: spans})
	if err != nil {
		return errExport
	}
	return c.attempt(ctx, c.dest, exportBatch{Scope: c.scope, Provider: c.dest.Provider, Attempt: 1, Body: body})
}
