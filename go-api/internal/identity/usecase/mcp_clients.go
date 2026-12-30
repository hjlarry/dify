package usecase

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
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
	redirects := domain.MCPRedirects(body["redirect_uris"])
	if len(redirects) == 0 {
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

func invalidClient(message string) error { return domain.Reject(422, "invalid_client", message) }

func (c *Console) ResolveMCPClient(ctx context.Context, id string) (domain.MCPClient, error) {
	var empty domain.MCPClient
	if id == "" {
		return empty, invalidClient("client_id is required")
	}
	cached, err := c.Accounts.FindMCPClient(ctx, id)
	if err != nil {
		return empty, err
	}
	host, allowed := domain.ClientMetadataHost(id, c.Config.MCPClientMetadataHosts)
	if host == "" {
		if cached.Kind != "dcr" || c.Config.DisableOAuthRegistration {
			return empty, invalidClient("Unknown client")
		}
		return cached, nil
	}
	if !allowed {
		return empty, invalidClient("Clients from this host are not allowed")
	}
	if cached.Kind == "cimd" && time.Since(cached.FetchedAt) < 24*time.Hour {
		return cached, nil
	}
	if c.FetchClientMetadata == nil {
		return empty, domain.ErrUnavailable
	}
	body, err := c.FetchClientMetadata(ctx, id)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		if cached.Kind == "cimd" {
			return cached, nil
		}
		return empty, invalidClient("The client metadata document could not be fetched")
	}
	// A reachable but changed client cannot keep its former redirect URLs
	// merely by publishing malformed metadata.
	if len(body) > domain.ClientMetadataLimit {
		return empty, invalidClient("The client metadata document is larger than 5 KiB")
	}
	var document any
	if json.Unmarshal(body, &document) != nil {
		return empty, invalidClient("The client metadata document is not valid JSON")
	}
	data, _ := document.(map[string]any)
	if data["client_id"] != id {
		return empty, invalidClient("The client metadata document names a different client")
	}
	redirects := domain.MCPRedirects(data["redirect_uris"])
	if len(redirects) == 0 {
		return empty, invalidClient("The client metadata document has invalid redirect URIs")
	}
	client := domain.MCPClient{ClientID: id, Name: domain.MCPDisplayName(data["client_name"], host), Redirects: redirects, Kind: "cimd"}
	return c.Accounts.SaveMCPMetadata(ctx, client)
}
