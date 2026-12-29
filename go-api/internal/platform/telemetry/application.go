package telemetry

import (
	"context"
	"errors"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdk "go.opentelemetry.io/otel/sdk/trace"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

// A Scope is populated from authenticated application or worker state.
type Scope struct{ Tenant, App string }
type Destination struct {
	Endpoint string
	Headers  map[string]string
	Updated  time.Time
}
type Resolve func(context.Context, Scope) (Destination, error)

type applications struct {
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
		for _, attr := range span.Attributes() {
			switch attr.Key {
			case "dify.tenant.id":
				key.Tenant = attr.Value.AsString()
			case "dify.app.id":
				key.App = attr.Value.AsString()
			}
		}
		if key.App != "" && key.Tenant != "" {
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
		if len(eligible) > 0 && a.send(ctx, dest, eligible) != nil {
			failure = errExport
		}
	}
	return failure
}

func (a applications) send(ctx context.Context, d Destination, spans []sdk.ReadOnlySpan) error {
	if _, err := endpoint(d.Endpoint); err != nil {
		return err
	}
	client := &http.Client{Timeout: a.timeout, Transport: scopedHeaders{base: a.transport, dest: d},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	exp, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(d.Endpoint), otlptracehttp.WithHTTPClient(client),
		otlptracehttp.WithRetry(otlptracehttp.RetryConfig{Enabled: false}), otlptracehttp.WithTimeout(a.timeout))
	if err != nil {
		return errExport
	}
	err = exp.ExportSpans(ctx, spans)
	return errors.Join(err, exp.Shutdown(ctx))
}

// The official exporter also reads deployment OTEL_* environment headers.
// Rebuild headers at the final HTTP boundary, never forwarding credentials
// or cookies belonging to the system collector to an app-configured host.
type scopedHeaders struct {
	base http.RoundTripper
	dest Destination
}

func (t scopedHeaders) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.String() != t.dest.Endpoint {
		return nil, errConfig
	}
	req := r.Clone(r.Context())
	req.Header = make(http.Header)
	for _, key := range []string{"Content-Type", "Content-Encoding"} {
		if value := r.Header.Get(key); value != "" {
			req.Header.Set(key, value)
		}
	}
	for k, v := range t.dest.Headers {
		req.Header.Set(k, v)
	}
	return t.base.RoundTrip(req)
}
