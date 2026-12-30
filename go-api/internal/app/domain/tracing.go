package domain

import (
	"context"
	"encoding/json"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type TracePolicy struct {
	Enabled        bool    `json:"enabled"`
	Provider       *string `json:"tracing_provider"`
	CaptureContent bool    `json:"capture_content"`
	CaptureAgent   bool    `json:"capture_agent"`
}

// A damaged policy disables export. Do not guess a destination when several
// saved integrations exist for one app.
func ReadTracePolicy(raw string) TracePolicy {
	p := TracePolicy{CaptureAgent: true}
	if json.Unmarshal([]byte(raw), &p) != nil {
		return TracePolicy{CaptureAgent: true}
	}
	return p
}

type TraceDestination struct {
	Provider string
	Config   string
	Updated  time.Time
}

func TraceSecrets(provider string) []string {
	switch provider {
	case "langfuse":
		return []string{"public_key", "secret_key"}
	case "langsmith":
		return []string{"api_key"}
	}
	return nil
}

var ErrTraceProvider = identity.Reject(400, "unsupported_tracing_provider", "The tracing provider is not supported.")

// The acknowledgement refers to exporter acceptance, not query visibility.
func TraceCapabilities(provider string, collect bool) (View, error) {
	if len(TraceSecrets(provider)) == 0 {
		return nil, ErrTraceProvider
	}
	return View{
		"provider": provider, "api_collection_enabled": collect,
		"agent_spans": true, "session": true, "native_usage": true, "native_cost": true,
		"trace_url": true, "span_url": true, "export_ack": "accepted",
	}, nil
}

type TraceQueue interface {
	TraceTerminals
	PendingTraces(ctx context.Context, wait, lease time.Duration, reconcile bool) ([]TraceRunRef, error)
	ClaimTrace(ctx context.Context, ref TraceRunRef, token string, wait, lease time.Duration) (bool, error)
	ClaimedTrace(ctx context.Context, ref TraceRunRef, token string) (TraceEnvelope, error)
	RenewTrace(ctx context.Context, ref TraceRunRef, token string) (bool, error)
	FinishTrace(ctx context.Context, ref TraceRunRef, token string, result TraceExportResult, maxAttempts int) error
	ReleaseTrace(ctx context.Context, ref TraceRunRef, ack bool) error
	PurgeTraces(ctx context.Context, cutoff time.Time) error
}

type Tracing interface {
	BindCallTrace(ctx context.Context, p run.CallParent, tracing *run.ApplicationTrace) error
	BoundTraceCall(ctx context.Context, w run.CallWork) (string, string, error)
	TraceQueue
	FrozenTrace(context.Context, TraceOrigin) (TraceSnapshot, error)
	FreezeTrace(context.Context, TraceOrigin) (TraceSnapshot, error)
	OpenTraceInvocation(ctx context.Context, tenant, run string, a TraceAttempt) (TraceSnapshot, TraceInvocation, error)
	IngestTrace(ctx context.Context, batch AgentTraceBatch, maxSpans, maxBytes int) error
	TraceRun(ctx context.Context, sc Scope, source TraceSource) (TraceRunStatus, error)
	TracePolicy(context.Context, Scope) (TracePolicy, error)
	TraceDestination(ctx context.Context, tenant, app string) (TraceDestination, error)
	TraceConfig(ctx context.Context, sc Scope, provider string) (*TraceConfig, error)
	SaveTraceConfig(ctx context.Context, sc Scope, provider, encrypted string, previous *TraceConfig, activate bool) error
	DeleteTraceConfig(ctx context.Context, sc Scope, provider string) error
	SetTracePolicy(ctx context.Context, sc Scope, policy TracePolicy, previous *TraceConfig) error
}
