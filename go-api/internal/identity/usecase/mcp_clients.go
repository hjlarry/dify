package usecase

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) RequireMCP() error {
	for _, r := range c.MCPResources() {
		if r.Enabled {
			return nil
		}
	}
	return domain.Reject(404, "agent_access_unavailable", "MCP connections are not enabled")
}

type MCPThrottle struct {
	*domain.Rejection
	RetryAfter int
}

func (c *Console) RegisterMCPClient(ctx context.Context, body map[string]any, ip string) (domain.MCPClient, error) {
	var client domain.MCPClient
	if c.Config.DisableOAuthRegistration {
		return client, domain.Reject(403, "access_denied", "Client registration is turned off")
	}
	count, retry, err := c.Sessions.CountMCPRegistrations(ctx, ip, false)
	if err != nil {
		return client, err
	}
	if count > c.Config.MCPRegistrationPerIP {
		return client, &MCPThrottle{domain.Reject(429, "slow_down", "Too many client registrations; try again later"), retry}
	}
	count, retry, err = c.Sessions.CountMCPRegistrations(ctx, ip, true)
	if err != nil {
		return client, err
	}
	if count > c.Config.MCPRegistrationGlobal {
		return client, &MCPThrottle{domain.Reject(429, "temporarily_unavailable", "Client registration is temporarily unavailable; try again later"), retry}
	}
	uris, _ := body["redirect_uris"].([]any)
	redirects := make([]string, 0, len(uris))
	for _, value := range uris {
		uri, _ := value.(string)
		if !domain.MCPRedirect(uri) {
			break
		}
		redirects = append(redirects, uri)
	}
	if len(redirects) == 0 || len(redirects) != len(uris) {
		return client, domain.Reject(400, "invalid_redirect_uri", "redirect_uris must list HTTPS or loopback HTTP URLs")
	}
	if raw := body["grant_types"]; raw != nil {
		types, _ := raw.([]any)
		allowed := false
		for _, grant := range types {
			if grant == "authorization_code" {
				allowed = true
				break
			}
		}
		if !allowed {
			return client, domain.Reject(400, "invalid_client_metadata", "grant_types must include authorization_code")
		}
	}
	var value [18]byte
	if _, err = rand.Read(value[:]); err != nil {
		return client, err
	}
	client = domain.MCPClient{ID: uuid.NewString(), ClientID: "dfokc_" + base64.RawURLEncoding.EncodeToString(value[:]), Kind: "dcr", Name: domain.MCPDisplayName(body["client_name"], "MCP client"), Redirects: redirects, IssuedAt: time.Now().UTC()}
	return client, c.Accounts.RegisterMCPClient(ctx, client)
}
