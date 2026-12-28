package domain

import (
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrBindingProvider = identity.Reject(400, "unsupported_data_source_api_key_auth_provider", "The data-source API-key authentication provider is not supported.")
	ErrBindingRejected = identity.Reject(400, "data_source_api_key_auth_credentials_rejected", "The data-source provider rejected the API-key authentication credentials.")
	ErrBindingDown     = identity.Reject(502, "data_source_api_key_auth_provider_unavailable", "The data-source API-key authentication provider is temporarily unavailable.")
)

type SourceKeyInput struct {
	Category    string `json:"category"`
	Provider    string `json:"provider"`
	Credentials struct {
		Kind   string `json:"auth_type"`
		Config Object `json:"config"`
	} `json:"credentials"`
}

func (i SourceKeyInput) Access() (WebAccess, error) {
	p, err := LookupSource(i.Provider)
	if err != nil || p.DefaultURL == "" {
		return WebAccess{}, ErrBindingProvider
	}
	if i.Category == "" || len([]rune(i.Category)) > 255 || strings.TrimSpace(Text(i.Credentials.Config["api_key"])) == "" || i.Credentials.Kind == "" {
		return WebAccess{}, Invalid("Invalid credentials.")
	}
	want, display := "bearer", "Firecrawl auth type must be Bearer"
	switch i.Provider {
	case "watercrawl":
		want, display = "x-api-key", "WaterCrawl auth type must be x-api-key"
	case "jinareader":
		display = "Jina Reader auth type must be Bearer"
	}
	if i.Credentials.Kind != want {
		return WebAccess{}, identity.Reject(400, "invalid_data_source_api_key_auth_credentials", "Invalid auth type, "+display)
	}
	p.Secret = "api_key"
	return p.Website(i.Credentials.Config)
}
