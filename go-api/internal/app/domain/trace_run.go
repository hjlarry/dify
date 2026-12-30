package domain

import (
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrTraceSource = identity.Reject(404, "tracing_source_not_found", "The tracing source does not exist in this application.")
	ErrTraceNode   = identity.Reject(404, "tracing_node_not_found", "The Agent node invocation does not belong to this trace.")
)

type TraceSource struct{ Kind, ID, Node string }

// Only the provider-facing identifiers and frozen links belong in Console.
// RunID is an internal identifier used to retry the exact selected record.
type TraceRunStatus struct {
	RunID          string  `json:"-"`
	Status         string  `json:"status"`
	SourceKind     string  `json:"source_kind"`
	SourceID       string  `json:"source_id"`
	Provider       *string `json:"provider"`
	TraceID        *string `json:"trace_id"`
	TraceURL       *string `json:"trace_url"`
	SpanURL        *string `json:"span_url"`
	ProjectURL     *string `json:"project_url"`
	Revision       *string `json:"config_revision"`
	CaptureContent *bool   `json:"capture_content"`
	CaptureAgent   *bool   `json:"capture_agent"`
	SpanCount      *int32  `json:"span_count"`
	Attempts       *int32  `json:"attempts"`
	ErrorCode      *string `json:"error_code"`
	AcceptedAt     *string `json:"accepted_at"`
	Queryable      *bool   `json:"queryable"`
	Capabilities   View    `json:"capabilities"`
}

func (s *TraceRunStatus) FrozenDestination(provider, encrypted string) {
	if provider == "" {
		return
	}
	s.Provider = &provider
	caps, err := TraceCapabilities(provider, false)
	if err != nil {
		return
	}
	delete(caps, "api_collection_enabled")
	s.Capabilities = caps
	cfg := TraceConfig{Provider: provider, Encrypted: encrypted}
	if v, err := cfg.Present(); err == nil {
		fields, _ := v["tracing_config"].(View)
		if link, ok := fields["project_url"].(string); ok {
			s.ProjectURL = &link
		}
	}
}
