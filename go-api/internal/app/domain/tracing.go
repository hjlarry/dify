package domain

import (
	"encoding/json"
	"time"
)

type TracePolicy struct {
	Enabled        bool   `json:"enabled"`
	Provider       string `json:"tracing_provider"`
	CaptureContent bool   `json:"capture_content"`
	CaptureAgent   bool   `json:"capture_agent"`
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
