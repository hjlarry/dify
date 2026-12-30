package domain

import (
	"context"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

var (
	ErrTriggerClientChanged = identity.Reject(409, "trigger_oauth_client_changed", "The trigger OAuth client configuration changed. Reload it before saving again.")
	ErrTriggerClientConfig  = identity.Reject(500, "trigger_oauth_client_config_invalid", "The stored trigger OAuth client configuration is invalid.")
	ErrToolClientChanged    = identity.Reject(409, "conflict", "The OAuth client changed. Reload it before saving again.")
)

// OAuthProvider keeps tool and trigger clients separate even when the same
// installation declares both under an identical provider name.
type OAuthProvider struct {
	ID
	Trigger bool
}

type OAuthClientSnapshot struct {
	ID, Sealed, System, SystemID string
	Enabled                      bool
}

type OAuthClientStore interface {
	SaveOAuthAttempt(context.Context, OAuthAttempt) (string, error)
	TakeOAuthAttempt(context.Context, string) (OAuthAttempt, error)
	CreateOAuthTool(context.Context, Scope, ID, string, string, int64) (string, error)
	ReadOAuthClient(context.Context, Scope, OAuthProvider) (OAuthClientSnapshot, error)
	SaveOAuthClient(context.Context, Scope, OAuthProvider, OAuthClientSnapshot, string, bool) error
	DeleteOAuthClient(context.Context, Scope, OAuthProvider) error
}
