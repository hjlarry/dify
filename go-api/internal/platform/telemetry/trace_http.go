package telemetry

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"

	otlp "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
)

// DeliveryOutcome distinguishes a safe retry from a write whose outcome is unknown.
type DeliveryOutcome uint8

const (
	TraceRejected DeliveryOutcome = iota
	TraceAcknowledged
	TraceRetryable
	TraceUncertain
)

// SendTrace makes one OTLP/HTTP attempt. Build headers from the current
// destination only. Deployment headers never belong on tenant requests.
func SendTrace(ctx context.Context, client *http.Client, provider string, dest Destination, body []byte) DeliveryOutcome {
	if _, err := endpoint(dest.Endpoint); err != nil || len(body) == 0 {
		return TraceRejected
	}
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }, WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, dest.Endpoint, bytes.NewReader(body))
	if err != nil {
		return TraceRejected
	}
	for k, v := range dest.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Accept", "application/x-protobuf")
	if provider == "langfuse" {
		req.Header.Set("x-langfuse-ingestion-version", "4")
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, outbound.ErrDestination) {
			return TraceRejected
		}
		if sent.Load() {
			return TraceUncertain
		}
		return TraceRetryable
	}
	defer func() { _ = resp.Body.Close() }()
	code := resp.StatusCode
	if code == 408 || code == 425 || code == 429 || code >= 500 && code != 501 {
		return TraceRetryable
	}
	if code < 200 || code >= 300 {
		return TraceRejected
	}
	return traceAck(resp)
}

// A lost, unreadable or partial acknowledgment does not prove rejection.
// The next attempt needs explicit approval to risk sending duplicates.
func traceAck(resp *http.Response) DeliveryOutcome {
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return TraceUncertain
	}
	if len(body) == 0 {
		return TraceAcknowledged
	}
	ack := &otlp.ExportTraceServiceResponse{}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
		err = protojson.Unmarshal(body, ack)
	} else {
		err = proto.Unmarshal(body, ack)
	}
	if err != nil || ack.GetPartialSuccess().GetRejectedSpans() != 0 {
		return TraceUncertain
	}
	return TraceAcknowledged
}
