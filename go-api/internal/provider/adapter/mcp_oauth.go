package adapter

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"

	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type MCPOAuth struct{ client *http.Client }

func NewMCPOAuth() *MCPOAuth {
	c := outbound.NewClient(10 * time.Second)
	// Neither credentials nor code verifiers may be relayed through redirects.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &MCPOAuth{client: c}
}

var errMCPAuth = errors.New("MCP authorization failed")

func (m *MCPOAuth) request(ctx context.Context, endpoint string, body []byte, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return errMCPAuth
	}
	req.Header.Set("User-Agent", "Dify")
	req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := m.client.Do(req)
	if err != nil {
		return errMCPAuth
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return errMCPAuth
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit || json.Unmarshal(raw, out) != nil {
		return errMCPAuth
	}
	return nil
}

func mcpEndpoint(text string) *url.URL {
	u, err := url.Parse(text)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Fragment != "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil
	}
	return u
}

// A challenge may give either an absolute or an origin-relative protected
// resource metadata URL. Scope values may contain spaces.
var mcpChallengeParam = regexp.MustCompile(`(?i)(?:^|[ ,\t])(resource_metadata|scope)\s*=\s*(?:"([^"]*)"|([^,\s]+))`)

func mcpResourceURLs(server *url.URL, hint string) []string {
	origin := url.URL{Scheme: server.Scheme, Host: server.Host}
	var paths []string
	if hint != "" {
		if ref, err := url.Parse(hint); err == nil && (ref.IsAbs() || strings.HasPrefix(hint, "/")) {
			resolved := origin.ResolveReference(ref).String()
			if mcpEndpoint(resolved) != nil {
				paths = append(paths, resolved)
			}
		}
	}
	root := origin.String() + "/.well-known/oauth-protected-resource"
	suffix := strings.TrimRight(server.EscapedPath(), "/")
	return slices.Compact(append(paths, root+suffix, root))
}

func mcpAuthorizationURLs(server *url.URL) []string {
	origin := server.Scheme + "://" + server.Host
	root := origin + "/.well-known/"
	paths := []string{root + "oauth-authorization-server", root + "openid-configuration"}
	if suffix := strings.TrimRight(server.EscapedPath(), "/"); suffix != "" {
		paths = append(paths, root+"openid-configuration"+suffix, origin+suffix+"/.well-known/openid-configuration", root+"oauth-authorization-server"+suffix)
	}
	return paths
}

type mcpServerMetadata struct {
	Authorization string   `json:"authorization_endpoint"`
	Token         string   `json:"token_endpoint"`
	Registration  string   `json:"registration_endpoint"`
	Grants        []string `json:"grant_types_supported"`
	Responses     []string `json:"response_types_supported"`
	Scopes        []string `json:"scopes_supported"`
}

func (m *MCPOAuth) Discover(ctx context.Context, address, challenge, priorScope string) (domain.MCPMetadata, error) {
	var result domain.MCPMetadata
	server := mcpEndpoint(address)
	if server == nil {
		return result, errMCPAuth
	}
	params := map[string]string{}
	for _, match := range mcpChallengeParam.FindAllStringSubmatch(challenge, -1) {
		params[strings.ToLower(match[1])] = cmp.Or(match[2], match[3])
	}
	var resourceScope string
	for _, path := range mcpResourceURLs(server, params["resource_metadata"]) {
		var meta struct {
			Servers []string `json:"authorization_servers"`
			Scopes  []string `json:"scopes_supported"`
		}
		if m.request(ctx, path, nil, &meta) != nil || meta.Servers == nil {
			continue
		}
		resourceScope = strings.Join(meta.Scopes, " ")
		if len(meta.Servers) > 0 {
			server = mcpEndpoint(meta.Servers[0])
			if server == nil {
				return result, errMCPAuth
			}
		}
		break
	}
	for _, path := range mcpAuthorizationURLs(server) {
		var meta mcpServerMetadata
		if m.request(ctx, path, nil, &meta) != nil || mcpEndpoint(meta.Token) == nil {
			continue
		}
		for i, g := range meta.Grants {
			meta.Grants[i] = strings.ToLower(g)
		}
		code := slices.Contains(meta.Grants, "authorization_code")
		if code && (mcpEndpoint(meta.Authorization) == nil || !slices.Contains(meta.Responses, "code")) {
			return result, errMCPAuth
		}
		if !code && len(meta.Grants) > 0 && !slices.Contains(meta.Grants, "client_credentials") {
			return result, errMCPAuth
		}
		return domain.MCPMetadata{Authorize: meta.Authorization, Token: meta.Token, Register: meta.Registration, Code: code,
			Refresh: slices.Contains(meta.Grants, "refresh_token"), Scope: cmp.Or(params["scope"], resourceScope, strings.Join(meta.Scopes, " "), priorScope)}, nil
	}
	return result, errMCPAuth
}

func (m *MCPOAuth) Register(ctx context.Context, endpoint, redirect string) (domain.MCPClient, error) {
	var client domain.MCPClient
	if mcpEndpoint(endpoint) == nil {
		return client, errMCPAuth
	}
	raw, _ := json.Marshal(domain.Object{"redirect_uris": []string{redirect}, "token_endpoint_auth_method": "none",
		"grant_types": []string{"refresh_token", "authorization_code"}, "response_types": []string{"code"}, "client_name": "Dify", "client_uri": "https://github.com/langgenius/dify"})
	if m.request(ctx, endpoint, raw, &client) != nil || client.ID == "" {
		return domain.MCPClient{}, errMCPAuth
	}
	return client, nil
}

func (m *MCPOAuth) Start(meta domain.MCPMetadata, clientID, redirect, state string) (string, string) {
	verifier := oauth2.GenerateVerifier()
	conf := oauth2.Config{ClientID: clientID, RedirectURL: redirect, Endpoint: oauth2.Endpoint{AuthURL: meta.Authorize}, Scopes: strings.Fields(meta.Scope)}
	return conf.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), verifier
}

func (m *MCPOAuth) Token(ctx context.Context, g domain.MCPGrant) (domain.Credentials, error) {
	if mcpEndpoint(g.Endpoint) == nil || g.Client.ID == "" {
		return nil, errMCPAuth
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, m.client)
	conf := oauth2.Config{ClientID: g.Client.ID, ClientSecret: g.Client.Secret, RedirectURL: g.Redirect,
		Endpoint: oauth2.Endpoint{TokenURL: g.Endpoint, AuthStyle: oauth2.AuthStyleInParams}}
	var token *oauth2.Token
	var err error
	switch {
	case g.Code != "":
		if g.Verifier == "" || g.Redirect == "" {
			return nil, errMCPAuth
		}
		token, err = conf.Exchange(ctx, g.Code, oauth2.VerifierOption(g.Verifier))
	case g.RefreshToken != "":
		token, err = conf.TokenSource(ctx, &oauth2.Token{RefreshToken: g.RefreshToken}).Token()
	default:
		style := oauth2.AuthStyleInHeader
		if g.Client.Secret == "" {
			style = oauth2.AuthStyleInParams
		}
		credentials := clientcredentials.Config{ClientID: g.Client.ID, ClientSecret: g.Client.Secret, Scopes: strings.Fields(g.Scope), TokenURL: g.Endpoint, AuthStyle: style}
		token, err = credentials.Token(ctx)
	}
	// OAuth errors can contain the entire response body.
	if err != nil || token == nil || token.AccessToken == "" {
		return nil, errMCPAuth
	}
	out := domain.Credentials{"access_token": token.AccessToken, "token_type": token.Type()}
	if token.RefreshToken != "" {
		out["refresh_token"] = token.RefreshToken
	}
	if scope, _ := token.Extra("scope").(string); scope != "" {
		out["scope"] = scope
	}
	if !token.Expiry.IsZero() {
		out["expires_in"] = int64(time.Until(token.Expiry).Round(time.Second) / time.Second)
	}
	if g.Code == "" && g.RefreshToken == "" {
		out["grant_type"] = "client_credentials"
	}
	return out, nil
}
