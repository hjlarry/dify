package provider_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type mcpIssuer struct {
	t          *testing.T
	clientOnly atomic.Bool
	attempts   atomic.Int32
}

func (i *mcpIssuer) Discover(ctx context.Context, server, challenge, prior string) (domain.MCPMetadata, error) {
	if server != "https://provider.example/mcp" || challenge != "Bearer" {
		i.t.Error("discovery")
	}
	return domain.MCPMetadata{Token: "https://issuer.example/token", Register: "https://issuer.example/register", Code: !i.clientOnly.Load(), Refresh: true}, nil
}
func (i *mcpIssuer) Register(ctx context.Context, endpoint, redirect string) (domain.MCPClient, error) {
	if !strings.HasSuffix(endpoint, "/register") || !strings.HasSuffix(redirect, "/mcp/oauth/callback") {
		i.t.Error("registration")
	}
	return domain.MCPClient{ID: "dynamic-client", Secret: "registration-secret"}, nil
}
func (i *mcpIssuer) Start(meta domain.MCPMetadata, id, redirect, nonce string) (string, string) {
	if id != "dynamic-client" {
		i.t.Error("wrong dynamically registered client")
	}
	return "https://issuer.example/authorize?state=" + nonce, "private-proof"
}
func (i *mcpIssuer) Token(ctx context.Context, g domain.MCPGrant) (domain.Credentials, error) {
	i.attempts.Add(1)
	if g.Client.Secret != "registration-secret" || g.Client.ID != "dynamic-client" || g.Endpoint != "https://issuer.example/token" {
		i.t.Error("wrong token endpoint or client")
	}
	switch {
	case i.clientOnly.Load():
		if g.RefreshToken != "" || g.Code != "" {
			i.t.Error("wrong client grant")
		}
	case g.RefreshToken != "":
		if g.RefreshToken != "next-refresh" {
			i.t.Error("wrong refresh grant")
		}
	default:
		if g.Code != "a+b" || g.Verifier != "private-proof" || !strings.HasSuffix(g.Redirect, "/mcp/oauth/callback") {
			i.t.Error("wrong authorization code grant")
		}
	}
	return domain.Credentials{"access_token": "issued-secret", "token_type": "bearer", "refresh_token": "next-refresh", "expires_in": 3500}, nil
}

func TestMCPAuthorization(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) { t.Error(call.Path); http.NotFound(w, r) })
	var s *usecase.Service
	issuer := &mcpIssuer{t: t}
	var ready, disconnected atomic.Bool
	c := serveConfigured(t, d, func(svc *usecase.Service) {
		s = svc
		s.Auth.Config.ConsoleWebURL = "https://app.example"
		s.Auth.Config.ConsoleAPIURL = "http://api.example"
		s.MCPOAuth = issuer
		s.CheckMCP = func(ctx context.Context, tenant string, row domain.MCPTool) error {
			if disconnected.Load() {
				return domain.ErrDaemon
			}
			if ready.Load() {
				return nil
			}
			return &domain.MCPChallenge{Authenticate: "Bearer"}
		}
		s.DiscoverMCP = func(ctx context.Context, tenant string, row domain.MCPTool) ([]obj, error) {
			return nil, &domain.MCPChallenge{Authenticate: "Bearer"}
		}
	})
	c.Login()
	const path = ws + "tool-provider/mcp"
	body := obj{"name": "Documents", "server_identifier": "docs", "icon": "D", "icon_type": "emoji", "server_url": "https://provider.example/mcp"}
	id := c.JSON("POST", path, body, 200)["id"].(string)
	auth := obj{"provider_id": id}
	c.JSON("POST", path+"/auth", obj{"provider_id": id, "authorization_code": "no-state"}, 400)
	start := func() string {
		t.Helper()
		out := c.JSON("POST", path+"/auth", auth, 200)
		target, err := url.Parse(out["authorization_url"].(string))
		if err != nil || target.Host != "issuer.example" {
			t.Fatal("consent redirect")
		}
		nonce := target.Query().Get("state")
		raw, err := c.Storage.Redis.Get(t.Context(), "oauth_state:"+nonce).Result()
		if err != nil || strings.Contains(raw, "registration-secret") || strings.Contains(raw, "provider.example") {
			t.Fatal("overbroad consent state")
		}
		return nonce
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	finish := func(nonce string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", c.URL+"/console/api/mcp/oauth/callback?state="+nonce+"&code=a%2Bb", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != want || want == 302 && res.Header.Get("Location") != "https://app.example/oauth-callback" {
			t.Fatal("callback", res.StatusCode)
		}
	}
	nonce := start()
	body["provider_id"], body["name"], body["server_url"] = id, "Updated", "[__HIDDEN__]"
	c.JSON("PUT", path, body, 200)
	finish(nonce, 409)
	finish(nonce, 403)
	if issuer.attempts.Load() != 0 {
		t.Fatal("exchanged for an obsolete revision")
	}
	nonce = start()
	finish(nonce, 302)
	finish(nonce, 403)
	got := c.JSON("GET", path+"/tools/"+id, nil, 200)
	raw, _ := json.Marshal(got)
	if got["is_team_authorization"] != true || got["is_dynamic_registration"] != true || strings.Contains(string(raw), "issued-secret") || strings.Contains(string(raw), "registration-secret") {
		t.Fatal("unsafe authorized provider")
	}
	saved, err := s.Store.MCPConfiguration(t.Context(), c.Tenant, id)
	if err != nil || strings.Contains(saved.MCP.Credentials, "registration-secret") || strings.Contains(saved.MCP.Credentials, "next-refresh") || strings.Contains(saved.MCP.Credentials, "issued-secret") {
		t.Fatal("plaintext provider credentials")
	}
	// Simultaneous workflow rejections share one rotating refresh token.
	errs := make(chan error, 5)
	for range cap(errs) {
		go func() {
			updated, err := s.RenewMCP(t.Context(), c.Tenant, saved.MCP, "Bearer")
			if err == nil && updated.Credentials == saved.MCP.Credentials {
				err = domain.ErrCredentialChanged
			}
			errs <- err
		}()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if issuer.attempts.Load() != 2 {
		t.Fatal("multiple token rotations")
	}
	var listings atomic.Int32
	s.DiscoverMCP = func(ctx context.Context, tenant string, row domain.MCPTool) ([]obj, error) {
		if listings.Add(1) == 1 {
			return nil, &domain.MCPChallenge{Authenticate: "Bearer"}
		}
		return []obj{{"name": "read", "inputSchema": obj{"type": "object"}}}, nil
	}
	if len(c.JSON("GET", path+"/update/"+id, nil, 200)["tools"].([]any)) != 1 || listings.Load() != 2 || issuer.attempts.Load() != 3 {
		t.Fatal("catalog retry")
	}
	c.JSON("POST", path+"/auth", auth, 200)
	issuer.clientOnly.Store(true)
	c.JSON("POST", path+"/auth", auth, 200)
	ready.Store(true)
	c.JSON("POST", path+"/auth", auth, 200)
	if issuer.attempts.Load() != 5 {
		t.Fatal("unexpected grant count", issuer.attempts.Load())
	}

	// Existing 1.21.1 consents carry no actor or revision. Bind them to
	// the original address, client ID and separately encrypted verifier.
	issuer.clientOnly.Store(false)
	latest, err := s.Store.MCPConfiguration(t.Context(), c.Tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	previous, err := domain.ParseCredentials(latest.MCP.Credentials)
	if err != nil {
		t.Fatal(err)
	}
	previous["code_verifier"] = "private-proof"
	latest.MCP.Credentials, err = s.Vault.Encrypt(t.Context(), c.Tenant, previous, []string{"code_verifier"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Store.SaveMCPAuthorization(t.Context(), c.Tenant, latest.MCP); err != nil {
		t.Fatal(err)
	}
	legacy := obj{"tenant_id": c.Tenant, "provider_id": id, "code_verifier": "private-proof", "redirect_uri": "http://api.example/console/api/mcp/oauth/callback", "server_url": "https://provider.example/mcp", "metadata": obj{"token_endpoint": "https://issuer.example/token"}, "client_information": obj{"client_id": "dynamic-client"}}
	for _, status := range []int{302, 403} {
		payload, _ := json.Marshal(legacy)
		if err = c.Storage.Redis.Set(t.Context(), "oauth_state:"+nonce, payload, domain.OAuthTTL).Err(); err != nil {
			t.Fatal(err)
		}
		finish(nonce, status)
	}

	// An explicit authorization attempt against a disconnected server
	// must clear the tools and stored secrets in the release JSON format.
	before, err := s.Store.MCPConfiguration(t.Context(), c.Tenant, id)
	if err != nil || !before.MCP.Authed || before.MCP.Credentials == "" || before.MCP.Credentials == "{}" {
		t.Fatal("missing authorization before disconnect", err)
	}
	disconnected.Store(true)
	failure := c.JSON("POST", path+"/auth", auth, 400)
	disconnected.Store(false)
	if failure["code"] != "bad_request" || failure["message"] != "Failed to connect to MCP server." {
		t.Fatal(failure)
	}
	after, err := s.Store.MCPConfiguration(t.Context(), c.Tenant, id)
	if err != nil || after.MCP.Authed || after.MCP.Credentials != "{}" || after.MCP.Tools != "[]" || after.MCP.Revision <= before.MCP.Revision {
		t.Fatal("credentials or tools survived disconnect", err)
	}
	if _, err := s.Store.SaveMCPAuthorization(t.Context(), c.Tenant, before.MCP); err != domain.ErrCredentialChanged {
		t.Fatal("stale refresh restored cleared credentials", err)
	}

	// Start a second interactive consent and revoke membership before completion.
	issuer.clientOnly.Store(false)
	ready.Store(false)
	body["authentication"] = obj{"client_id": "dynamic-client", "client_secret": "registration-secret"}
	c.JSON("PUT", path, body, 200)
	nonce = start()
	pgtest.Exec(t, c.Storage.PG, "DELETE FROM tenant_account_joins WHERE tenant_id=$1 AND account_id=$2", c.Tenant, c.Account)
	finish(nonce, 403)
	if issuer.attempts.Load() != 6 {
		t.Fatal("consent after membership revocation")
	}
}
