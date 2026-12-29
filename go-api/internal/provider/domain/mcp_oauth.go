package domain

import "context"

type MCPMetadata struct {
	Authorize, Token, Register, Scope string
	Code, Refresh                     bool
}

type MCPClient struct {
	ID     string `json:"client_id"`
	Secret string `json:"client_secret"`
}

// A grant uses either a code and verifier, a stored refresh token, or
// the OAuth client's credentials. None of it belongs in a public response.
type MCPGrant struct {
	Endpoint, Scope          string
	Client                   MCPClient
	Code, Verifier, Redirect string
	RefreshToken             string
}

type MCPOAuth interface {
	Discover(context.Context, string, string, string) (MCPMetadata, error)
	Register(context.Context, string, string) (MCPClient, error)
	Start(metadata MCPMetadata, clientID, redirect, state string) (address, verifier string)
	Token(context.Context, MCPGrant) (Credentials, error)
}

// MCPAttempt binds a one-time PKCE challenge to a provider revision. Legacy
// Dify attempts contain the server URL and client ID instead of actor/revision.
type MCPAttempt struct {
	Tenant   string `json:"tenant_id"`
	Actor    string `json:"user_id,omitempty"`
	Provider string `json:"provider_id"`
	Revision int64  `json:"revision,omitempty"`
	Verifier string `json:"code_verifier"`
	Redirect string `json:"redirect_uri"`
	Metadata struct {
		Token string `json:"token_endpoint"`
	} `json:"metadata"`
	Server       string `json:"server_url,omitempty"`
	LegacyClient *struct {
		ID string `json:"client_id"`
	} `json:"client_information,omitempty"`
}
