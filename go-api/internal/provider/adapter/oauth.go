package adapter

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (c *Client) AuthorizationURL(ctx context.Context, d domain.Dispatch, redirect string, client domain.Credentials) (string, error) {
	var reply struct {
		URL string `json:"authorization_url"`
	}
	if d.Identifier == "" {
		return "", domain.ErrPluginIdentity
	}
	if err := c.first(ctx, d, "oauth/get_authorization_url", domain.Object{"redirect_uri": redirect, "system_credentials": client}, &reply); err != nil {
		return "", err
	}
	u, err := url.Parse(reply.URL)
	if err != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil {
		return "", domain.ErrProtocol
	}
	return reply.URL, nil
}

// Reconstruct the request as Dify does in _serialize_oauth_request. Only
// the encoded provider query crosses the boundary. The callback host and
// path are derived from configuration, never from browser headers or cookies.
func (c *Client) ExchangeOAuth(ctx context.Context, d domain.Dispatch, redirect string, client domain.Credentials, query string) (domain.OAuthGrant, error) {
	var out domain.OAuthGrant
	if d.Identifier == "" {
		return out, domain.ErrPluginIdentity
	}
	u, err := url.Parse(redirect)
	if err != nil || u.User != nil || !strings.HasPrefix(u.Path, "/") || strings.ContainsAny(u.Path+query, "\r\n \x00") {
		return out, domain.ErrProtocol
	}
	path := u.Path
	if query != "" {
		path += "?" + query
	}
	raw := "GET " + path + " HTTP/1.1\r\nHost: " + cmp.Or(u.Host, "localhost") + "\r\n\r\n"
	out.ExpiresAt = -1
	err = c.first(ctx, d, "oauth/get_credentials", domain.Object{"redirect_uri": redirect, "system_credentials": client, "raw_http_request": hex.EncodeToString([]byte(raw))}, &out)
	if err != nil {
		return domain.OAuthGrant{}, err
	}
	if len(out.Credentials) == 0 {
		return domain.OAuthGrant{}, domain.ErrProtocol
	}
	return out, nil
}

func (c *Client) RefreshOAuth(ctx context.Context, d domain.Dispatch, redirect string, client domain.Credentials) (domain.OAuthGrant, error) {
	out := domain.OAuthGrant{ExpiresAt: -1}
	if err := c.first(ctx, d, "oauth/refresh_credentials", domain.Object{"redirect_uri": redirect, "system_credentials": client}, &out); err != nil {
		return domain.OAuthGrant{}, err
	}
	if len(out.Credentials) == 0 {
		return domain.OAuthGrant{}, domain.ErrProtocol
	}
	return out, nil
}

// Revoke only the exact artifact that issued a personal OAuth grant. A
// replacement plugin must never receive another artifact's refresh token.
func (c *Client) RevokeOAuth(ctx context.Context, d domain.Dispatch, client domain.Credentials) (domain.CredentialCheck, error) {
	if d.Identifier == "" || d.ID.Check(d.Identifier) != nil {
		return domain.CredentialCheck{}, domain.ErrPluginIdentity
	}
	if len(d.Credentials) == 0 {
		return domain.CredentialCheck{}, domain.ErrCredentials
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var reply domain.Object
	err := c.first(ctx, d, "oauth/revoke_credentials", domain.Object{"system_credentials": client}, &reply)
	if err != nil {
		var plugin *domain.PluginError
		if errors.As(err, &plugin) && plugin.Kind == "NotImplementedError" {
			return domain.CredentialCheck{Status: "unsupported"}, nil
		}
		return domain.CredentialCheck{}, err
	}
	return credentialResult(reply, "revoked", "unsupported", "temporarily_unavailable", "failed")
}
