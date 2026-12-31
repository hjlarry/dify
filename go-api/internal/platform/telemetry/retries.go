package telemetry

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	otlp "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"
)

// Never persist a destination, its headers, or deployment-level spans.
type exportBatch struct {
	Scope
	ID, Provider string
	Attempt      int
	Body         []byte
}

func (b exportBatch) valid(id string) bool {
	if b.ID != id || b.App == "" || b.Tenant == "" || b.Provider == "" || b.Attempt < 2 {
		return false
	}
	var req otlp.ExportTraceServiceRequest
	if proto.Unmarshal(b.Body, &req) != nil {
		return false
	}
	seen := false
	for _, r := range req.ResourceSpans {
		for _, s := range r.ScopeSpans {
			for _, span := range s.Spans {
				var sc Scope
				for _, attr := range span.Attributes {
					switch attr.Key {
					case "dify.app.id":
						sc.App = attr.Value.GetStringValue()
					case "dify.tenant.id":
						sc.Tenant = attr.Value.GetStringValue()
					}
				}
				if b.Scope != sc {
					return false
				}
				seen = true
			}
		}
	}
	return seen
}

func retryDelay(attempt int) time.Duration {
	return time.Second * time.Duration(min(600, 10<<min(6, attempt-1)))
}

func (a applications) attempt(ctx context.Context, d Destination, b exportBatch) error {
	switch a.post(ctx, d, b.Body) {
	case TraceAcknowledged:
		return nil
	case TraceRetryable:
		if b.Attempt < a.attempts && b.Provider != "" && a.queue.Cache != nil {
			at := time.Now().Add(retryDelay(b.Attempt))
			b.ID = uuid.NewString()
			b.Attempt++
			if err := a.queue.Schedule(ctx, b.ID, b, at); err == nil {
				return nil
			}
		}
	}
	return errExport
}

func (a applications) retry(ctx context.Context) (bool, error) {
	var b exportBatch
	lease, err := a.queue.Claim(ctx, &b, func(id string) bool { return b.valid(id) })
	if err != nil || lease == "" {
		return false, err
	}
	d, lookup := a.resolve(ctx, b.Scope)
	// Fence stale workers and consume the receipt before writing to the network.
	// A process exit after this point must not replay an unconfirmed send.
	if err := a.queue.Settle(ctx, b.ID, lease, nil, 0); err != nil {
		return false, err
	}
	if lookup != nil {
		return true, errExport
	}
	if b.Attempt > a.attempts || d.Endpoint == "" || d.Provider != b.Provider {
		return true, nil
	}
	return true, a.attempt(ctx, d, b)
}

func (p *Provider) RunRetries(ctx context.Context, logger *slog.Logger) error {
	if p == nil || p.retries == nil {
		return nil
	}
	for ctx.Err() == nil {
		worked, err := p.retries.retry(ctx)
		if err != nil && ctx.Err() == nil {
			logger.WarnContext(ctx, "application trace retry failed")
		}
		if worked {
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return ctx.Err()
}
