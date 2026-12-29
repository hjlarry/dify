package telemetry

import (
	"context"
	"net/http"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// TraceParent is the only propagation field persisted with queued work.
// Neither baggage, tracestate nor request headers cross that boundary.
func TraceParent(ctx context.Context) string {
	var carrier = propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier["traceparent"]
}

func Parent(ctx context.Context, header string) context.Context {
	if header == "" {
		return ctx
	}
	return propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{"traceparent": header})
}

type response struct {
	http.ResponseWriter
	status int
}

func (r *response) Unwrap() http.ResponseWriter { return r.ResponseWriter }
func (r *response) WriteHeader(code int) {
	if r.status == 0 && (code >= 200 || code == 101) {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}
func (r *response) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = 200
	}
	return r.ResponseWriter.Write(b)
}

type streamResponse struct{ *response }

func (r streamResponse) Flush() {
	if r.status == 0 {
		r.status = 200
	}
	r.ResponseWriter.(http.Flusher).Flush()
}

func (p *Provider) HTTP(next http.Handler) http.Handler {
	if p == nil || p.tracer == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method := r.Method
		switch method {
		case "GET", "HEAD", "POST", "PUT", "DELETE", "PATCH", "OPTIONS", "CONNECT", "TRACE":
		default:
			method = "_OTHER"
		}
		ctx, span := p.tracer.Start(Parent(r.Context(), r.Header.Get("traceparent")), method, trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		req := r.WithContext(ctx)
		state := &response{ResponseWriter: w}
		var writer http.ResponseWriter = state
		if _, ok := w.(http.Flusher); ok {
			writer = streamResponse{state}
		}
		next.ServeHTTP(writer, req)
		if state.status == 0 {
			state.status = 200
		}
		span.SetAttributes(attribute.String("http.request.method", method), attribute.Int("http.response.status_code", state.status))
		// Only the ServeMux pattern is safe to export. URLs can carry site codes,
		// file signatures, temporary approval links and queries.
		if pattern := req.Pattern; pattern != "" {
			route := pattern
			if _, path, ok := strings.Cut(pattern, " "); ok {
				route = path
			}
			span.SetName(method + " " + route)
			span.SetAttributes(attribute.String("http.route", route))
		}
		if state.status >= 500 {
			span.SetStatus(codes.Error, "server error")
		}
	})
}
