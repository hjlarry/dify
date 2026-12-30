package adapter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	collector "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

type TraceExporter struct{ client *http.Client }

func NewTraceExporter() *TraceExporter {
	client := outbound.NewClient(30 * time.Second)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &TraceExporter{client: client}
}

func (e *TraceExporter) Export(ctx context.Context, provider string, dest telemetry.Destination, project string, tree domain.TraceTree) domain.TraceExportResult {
	chunks, result, err := encodeTrace(provider, project, tree, maxTraceRequest)
	if err != nil {
		return domain.TraceExportResult{Code: "tracing_payload_invalid"}
	}
	for i, chunk := range chunks {
		outcome := e.post(ctx, provider, dest, chunk)
		if outcome != domain.TraceAcknowledged {
			// A fresh attempt resends the entire tree, including every accepted chunk.
			if i > 0 {
				outcome = domain.TraceUncertain
			}
			return domain.TraceExportResult{Outcome: outcome}
		}
	}
	result.Outcome = domain.TraceAcknowledged
	return result
}

func (e *TraceExporter) post(ctx context.Context, provider string, dest telemetry.Destination, chunk *collector.ExportTraceServiceRequest) domain.ExportOutcome {
	body, err := proto.Marshal(chunk)
	if err != nil {
		return domain.TraceRejected
	}
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{WroteHeaders: func() { sent.Store(true) }, WroteRequest: func(httptrace.WroteRequestInfo) { sent.Store(true) }}
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodPost, dest.Endpoint, bytes.NewReader(body))
	if err != nil {
		return domain.TraceRejected
	}
	for k, v := range dest.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/x-protobuf")
	req.Header.Set("Accept", "application/x-protobuf")
	if provider == "langfuse" {
		req.Header.Set("x-langfuse-ingestion-version", "4")
	}
	resp, err := e.client.Do(req)
	if err != nil {
		if errors.Is(err, outbound.ErrDestination) {
			return domain.TraceRejected
		}
		if sent.Load() {
			return domain.TraceUncertain
		}
		return domain.TraceRetryable
	}
	defer resp.Body.Close()
	code := resp.StatusCode
	if code == 408 || code == 425 || code == 429 || code >= 500 && code != 501 {
		return domain.TraceRetryable
	}
	if code < 200 || code >= 300 {
		return domain.TraceRejected
	}
	return traceAck(resp)
}

// A lost, unreadable or partial acknowledgment does not prove rejection.
// The next attempt needs explicit approval to risk sending duplicates.
func traceAck(resp *http.Response) domain.ExportOutcome {
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return domain.TraceUncertain
	}
	if len(body) == 0 {
		return domain.TraceAcknowledged
	}
	ack := &collector.ExportTraceServiceResponse{}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
		err = protojson.Unmarshal(body, ack)
	} else {
		err = proto.Unmarshal(body, ack)
	}
	if err != nil || ack.GetPartialSuccess().GetRejectedSpans() != 0 {
		return domain.TraceUncertain
	}
	return domain.TraceAcknowledged
}
