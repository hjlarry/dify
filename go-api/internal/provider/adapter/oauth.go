package adapter

import (
	"cmp"
	"context"
	"encoding/hex"
	"net/url"
	"strings"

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

func (c *Client) RefreshOAuth(ctx context.Context, d domain.Dispatch, redirect string, client domain.Credentials) (domain.Credentials, int64, error) {
	out := domain.OAuthGrant{ExpiresAt: -1}
	if err := c.first(ctx, d, "oauth/refresh_credentials", domain.Object{"redirect_uri": redirect, "system_credentials": client}, &out); err != nil {
		return nil, 0, err
	}
	if len(out.Credentials) == 0 {
		return nil, 0, domain.ErrProtocol
	}
	return out.Credentials, out.ExpiresAt, nil
}
