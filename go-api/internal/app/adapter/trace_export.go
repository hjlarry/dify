package adapter

import (
	"context"
	"net/http"
	"time"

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
		body, err := proto.Marshal(chunk)
		outcome := domain.TraceRejected
		if err == nil {
			switch telemetry.SendTrace(ctx, e.client, provider, dest, body) {
			case telemetry.TraceAcknowledged:
				outcome = domain.TraceAcknowledged
			case telemetry.TraceRetryable:
				outcome = domain.TraceRetryable
			case telemetry.TraceUncertain:
				outcome = domain.TraceUncertain
			}
		}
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
