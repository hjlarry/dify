package domain

import (
	"context"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type ExternalTracingStore interface {
	ExternalTraceConfigs(context.Context, Scope) ([]ExternalTraceConfig, error)
	ExternalTraceConfig(context.Context, Scope, string) (*ExternalTraceConfig, error)
	SaveExternalTraceConfig(context.Context, Scope, ExternalTraceConfig, bool) error
}

type ExternalTraceConfig struct {
	Provider  string `json:"provider"`
	Revision  int    `json:"revision"`
	Enabled   bool   `json:"enabled"`
	Capture   bool   `json:"capture_content"`
	Encrypted string `json:"-"`
}

type ExternalTraceForm struct {
	Config   provider.Credentials `json:"config"`
	Enabled  *bool                `json:"enabled"`
	Capture  *bool                `json:"capture_content"`
	Revision *int                 `json:"expected_revision"`
}

func (c ExternalTraceConfig) Present() (View, error) {
	v, err := (TraceConfig{Provider: c.Provider, Encrypted: c.Encrypted}).Present()
	if err != nil {
		return nil, err
	}
	return View{"provider": c.Provider, "revision": c.Revision, "enabled": c.Enabled, "capture_content": c.Capture, "values": v["tracing_config"], "configured_secrets": v["configured_secrets"]}, nil
}
