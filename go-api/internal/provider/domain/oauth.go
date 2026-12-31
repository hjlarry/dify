package domain

import (
	"time"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

const OAuthTTL = 5 * time.Minute

var (
	ErrOAuthContext         = identity.Reject(403, "forbidden", "The OAuth context is missing, expired or invalid.")
	ErrOAuthClient          = identity.Reject(403, "forbidden", "no oauth available client config found for this tool provider")
	ErrToolOAuthMissing     = identity.Reject(403, "forbidden", "context_id not found")
	ErrToolOAuthInvalid     = identity.Reject(403, "forbidden", "Invalid context_id")
	ErrOAuthProvider        = identity.Reject(502, "oauth_provider_error", "The tool provider could not complete OAuth authorization.")
	ErrTriggerOAuthContext  = identity.Reject(403, "trigger_oauth_context_invalid", "The trigger OAuth context is missing, expired or invalid.")
	ErrTriggerOAuthClient   = identity.Reject(404, "not_found", "No OAuth client configuration found for this trigger provider")
	ErrTriggerOAuthProvider = identity.Reject(502, "trigger_oauth_provider_error", "The trigger provider could not complete OAuth authorization.")
)

// OAuthAttempt uses the 1.21.1 proxy keys. Flow and Redirect are absent in
// pre-cutover attempts, which are still accepted for the five-minute window.
type OAuthAttempt struct {
	Tenant     string `json:"tenant_id"`
	Actor      string `json:"user_id"`
	Plugin     string `json:"plugin_id"`
	Provider   string `json:"provider"`
	Identifier string `json:"plugin_unique_identifier"`
	Visibility string `json:"visibility,omitempty"`
	Draft      string `json:"subscription_builder_id,omitempty"`
	Credential string `json:"credential_id,omitempty"`
	Flow       string `json:"oauth_flow,omitempty"`
	Redirect   string `json:"redirect_uri,omitempty"`
}

// OAuthGrant is returned by a pinned plugin package. Only display metadata
// known to the caller is copied to the stored credential.
type OAuthGrant struct {
	Credentials Credentials `json:"credentials"`
	Metadata    Object      `json:"metadata"`
	ExpiresAt   int64       `json:"expires_at"`
}
