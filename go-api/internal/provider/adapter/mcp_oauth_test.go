package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/oauth2"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestMCPOAuth(t *testing.T) {
	const redirect = "https://console.example.net/console/api/mcp/oauth/callback"
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		base := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/resource", "/.well-known/oauth-protected-resource/path":
			if r.Header.Get("MCP-Protocol-Version") != "2025-11-25" || r.URL.RawQuery != "" {
				t.Error("metadata request")
			}
			_, _ = fmt.Fprintf(w, `{"authorization_servers":[%q],"scopes_supported":["resource"]}`, base+"/auth")
		case "/.well-known/oauth-authorization-server":
			http.NotFound(w, r)
		case "/.well-known/openid-configuration":
			_, _ = fmt.Fprint(w, "{}")
		case "/.well-known/openid-configuration/auth":
			_, _ = fmt.Fprintf(w, `{"token_endpoint":%q,"authorization_endpoint":%q,"registration_endpoint":%q,"grant_types_supported":["authorization_code","refresh_token"],"response_types_supported":["code"],"scopes_supported":["other"]}`, base+"/token", base+"/authorize", base+"/register")
		case "/register":
			var body domain.Object
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["client_name"] != "Dify" || body["redirect_uris"].([]any)[0] != redirect {
				t.Error("registration")
			}
			_, _ = fmt.Fprint(w, `{"client_id":"demo","client_secret":"secret"}`)
		case "/token":
			if r.Method != "POST" || r.ParseForm() != nil {
				t.Error("token request")
				return
			}
			form := r.PostForm
			switch form.Get("grant_type") {
			case "authorization_code":
				if form.Get("code") != "ok" || form.Get("redirect_uri") != redirect || len(form.Get("code_verifier")) < 43 || form.Get("client_secret") != "secret" || form.Get("client_id") != "demo" {
					t.Error("code grant")
				}
			case "refresh_token":
				if form.Get("refresh_token") != "refresh" || form.Get("client_secret") != "secret" {
					t.Error("refresh grant")
				}
			case "client_credentials":
				id, secret, ok := r.BasicAuth()
				if !ok || id != "demo" || secret != "secret" || form.Get("scope") != "files list" {
					t.Error("client grant")
				}
			default:
				t.Error("grant type")
			}
			_, _ = fmt.Fprint(w, `{"access_token":"access","token_type":"Bearer","expires_in":3600,"scope":"files list","refresh_token":"new-refresh"}`)
		case "/failure":
			http.Error(w, "sensitive body", 400)
		default:
			t.Error("unknown route", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	m := NewMCPOAuth()
	if _, err := m.Discover(ctx, srv.URL+"/path", "", ""); err == nil || hits.Load() != 0 {
		t.Fatal("outbound policy")
	}
	m.client = srv.Client()
	server := srv.URL + "/path?token=not-forwarded"
	meta, err := m.Discover(ctx, server, `Bearer resource_metadata="/.well-known/resource", scope="files list"`, "old")
	if err != nil || !meta.Code || !meta.Refresh || meta.Scope != "files list" || meta.Token != srv.URL+"/token" || hits.Load() != 4 {
		t.Fatal("discovery", err, hits.Load())
	}
	second, err := m.Discover(ctx, server, "", "old")
	if err != nil || second.Scope != "resource" {
		t.Fatal("priority")
	}
	client, err := m.Register(ctx, meta.Register, redirect)
	if err != nil || client.ID != "demo" || client.Secret != "secret" {
		t.Fatal("register", err)
	}
	address, verifier := m.Start(meta, client.ID, redirect, "opaque")
	auth, err := url.Parse(address)
	if err != nil || auth.Path != "/authorize" || auth.Query().Get("state") != "opaque" || auth.Query().Get("code_challenge_method") != "S256" || auth.Query().Get("code_challenge") != oauth2.S256ChallengeFromVerifier(verifier) || auth.Query().Get("scope") != "files list" || strings.Contains(address, verifier) {
		t.Fatal("PKCE")
	}
	for _, grant := range []domain.MCPGrant{{Code: "ok", Redirect: redirect, Verifier: verifier}, {RefreshToken: "refresh"}, {Scope: meta.Scope}} {
		grant.Client, grant.Endpoint = client, meta.Token
		token, err := m.Token(ctx, grant)
		if err != nil || token["access_token"] != "access" || token["refresh_token"] != "new-refresh" || token["expires_in"] != int64(3600) || token["scope"] != "files list" {
			t.Fatal("grant", err)
		}
	}
	if _, err := m.Token(ctx, domain.MCPGrant{Client: client, Endpoint: srv.URL + "/failure"}); err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal("error response exposed")
	}
	if _, err := m.Register(ctx, "file:///incorrect", redirect); err == nil {
		t.Fatal("non http scheme")
	}
}
