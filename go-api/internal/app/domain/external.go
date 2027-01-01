package domain

import (
	"context"
	"strings"
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrExternalInput    = identity.Reject(400, "bad_request", "Invalid External Agent configuration.")
	ErrExternalConflict = identity.Reject(409, "conflict", "The external Agent has changed. Refresh and try again.")
	ErrExternalDisabled = identity.Reject(503, "service_unavailable", "External Agent execution is disabled in this deployment.")
)

type ExternalStore interface {
	ExternalFileStore
	ExternalTracingStore
	ExternalMonitoring
	ExternalObservationStore
	ExternalRuntime
	ExternalControl
	ExternalBindingStore
	ExternalRoster(context.Context, Scope, ExternalFilter) (ExternalPage, error)
	ExternalDetail(context.Context, Scope) (View, Connection, error)
	ExternalReferences(context.Context, Scope, []string, identity.Visibility) ([]View, error)
	ExternalInFlight(context.Context, Scope) (bool, error)
	ExternalOperation(context.Context, Scope, string) (View, error)
}

type ExternalFilter struct {
	Filter
	Enabled   *bool
	Ascending bool
}

type ExternalPage struct {
	Items    []View `json:"items"`
	Page     int    `json:"page"`
	Limit    int    `json:"limit"`
	Total    int    `json:"total"`
	Enabled  int    `json:"enabled_count"`
	Disabled int    `json:"disabled_count"`
}

// Connection contains only displayable fields from one immutable revision.
// The encrypted bearer and the original unfiltered card never enter this view.
type Connection struct {
	ID            string         `json:"revision_id"`
	Endpoint      string         `json:"endpoint"`
	Interface     string         `json:"interface_url"`
	AuthType      string         `json:"auth_type"`
	HasCredential bool           `json:"has_credential"`
	AuthCheck     string         `json:"auth_check"`
	Verified      time.Time      `json:"verified_at"`
	SavedBy       View           `json:"saved_by"`
	Saved         time.Time      `json:"saved_at"`
	Profile       string         `json:"profile"`
	Card          map[string]any `json:"card"`
	Capabilities  map[string]any `json:"capabilities"`
}

func DisplayCard(card map[string]any) map[string]any {
	safe := make(map[string]any)
	for _, key := range []string{"name", "description", "provider", "version", "documentationUrl", "skills", "defaultInputModes", "defaultOutputModes", "supportedInterfaces", "capabilities", "iconUrl"} {
		if value, ok := card[key]; ok {
			safe[key] = value
		}
	}
	return safe
}

func ExternalMediaType(raw string) string {
	media, _, _ := strings.Cut(raw, ";")
	media = strings.ToLower(strings.TrimSpace(media))
	switch media {
	case "image/jpg":
		return "image/jpeg"
	case "text/x-markdown":
		return "text/markdown"
	case "application/x-pdf":
		return "application/pdf"
	}
	return media
}

func AcceptsMode(media string, modes []any) bool {
	media = ExternalMediaType(media)
	prefix, _, _ := strings.Cut(media, "/")
	for _, v := range modes {
		mode, _ := v.(string)
		switch ExternalMediaType(mode) {
		case "*/*", media, prefix + "/*":
			return true
		}
	}
	return false
}

type ExternalFileType struct {
	Media      string   `json:"media_type"`
	Extensions []string `json:"extensions"`
}

func ExternalFileTypes(modes []any) ([]string, []ExternalFileType) {
	supported := []string{}
	types := []ExternalFileType{}
	for _, f := range []ExternalFileType{
		{"application/pdf", []string{".pdf"}},
		{"image/jpeg", []string{".jpg", ".jpeg"}},
		{"image/png", []string{".png"}},
		{"text/markdown", []string{".md", ".markdown"}},
		{"text/plain", []string{".txt"}},
	} {
		if AcceptsMode(f.Media, modes) {
			supported = append(supported, f.Media)
			types = append(types, f)
		}
	}
	return supported, types
}
