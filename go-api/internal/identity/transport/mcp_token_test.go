package transport_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const tokenPath = "/openapi/v1/oauth/token"
const revokePath = "/openapi/v1/oauth/revoke"
const oldTokenPath = "/mcp/knowledge/oauth/token"

func (f *mcpBrowser) exchange(code string) url.Values {
	return url.Values{"code": {code}, "client_id": {f.client}, "code_verifier": {mcpVerifier}, "redirect_uri": {mcpRedirect}, "grant_type": {"authorization_code"}}
}

func (f *mcpBrowser) tokenForm(path string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, req)
	return w
}

func (f *mcpBrowser) tokenResult(w *httptest.ResponseRecorder, status int, code string) map[string]any {
	f.t.Helper()
	result := payload(w)
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		f.t.Fatal("token response", w.Code, result["error"])
	}
	if status == 200 {
		if len(result) != 5 || result["token_type"] != "Bearer" || result["expires_in"] != float64(3600) || w.Header().Get("Pragma") != "no-cache" || result["scope"] != code ||
			!strings.HasPrefix(result["access_token"].(string), "dfoa_") || !strings.HasPrefix(result["refresh_token"].(string), "dfor_") {
			f.t.Fatal("token shape")
		}
	} else if len(result) != 2 || result["error"] != code || result["error_description"] == "" {
		f.t.Fatal("unexpected refusal", result["error"], result["error_description"])
	}
	return result
}

func (f *mcpBrowser) issueMCP() map[string]any {
	f.t.Helper()
	return f.tokenResult(f.tokenForm(tokenPath, f.exchange(f.authorize(nil))), 200, "openapi:read")
}

func TestMCPTokenHTTP(t *testing.T) {
	f := mcpBrowserFixture(t)
	f.auth.Config.OAuthRefreshTTL = 48 * time.Hour
	pair := f.issueMCP()
	access, refresh := pair["access_token"].(string), pair["refresh_token"].(string)
	f.request("GET", "/workspaces", access, "", 200)
	var valid bool
	if err := f.db.QueryRow(t.Context(), `select g.expires_at=r.expires_at and r.expires_at between now()+interval '47 hours' and now()+interval '49 hours' from oauth_grants g join oauth_refresh_tokens r on g.id=r.grant_id where r.token_hash=$1`, domain.OAuthDigest(refresh)).Scan(&valid); err != nil || !valid {
		t.Fatal(valid, err)
	}
	client := f.client
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {"other"}}
	f.tokenResult(f.tokenForm(tokenPath, form), 400, "invalid_grant")
	form.Set("client_id", client)
	form.Set("resource", mcpIssuer+domain.KnowledgeResource)
	f.tokenResult(f.tokenForm(oldTokenPath, form), 400, "invalid_target")
	form.Set("resource", mcpIssuer+domain.OpenAPIResource)
	f.auth.Config.DisableOAuthRegistration = true
	next := f.tokenResult(f.tokenForm(oldTokenPath, form), 200, "openapi:read")
	if next["refresh_token"] == refresh || next["access_token"] == access {
		t.Fatal("token not rotated")
	}
	f.request("GET", "/workspaces", access, "", 401)
	f.request("GET", "/workspaces", next["access_token"].(string), "", 200)
	if got := f.tokenResult(f.tokenForm(tokenPath, form), 400, "invalid_grant"); got["error_description"] != "The refresh token was already used" {
		t.Fatal(got)
	}
	f.request("GET", "/workspaces", next["access_token"].(string), "", 401)
	f.auth.Config.DisableOAuthRegistration = false
	for _, name := range []string{"access_token", "refresh_token"} {
		current := f.issueMCP()
		for _, path := range []string{revokePath, "/mcp/knowledge/oauth/revoke"} {
			w := f.tokenForm(path, url.Values{"token": {current[name].(string)}})
			if w.Code != 200 || w.Body.Len() != 0 {
				t.Fatal(w.Code)
			}
		}
		f.request("GET", "/workspaces", current["access_token"].(string), "", 401)
	}
}

type delayedMCPConnect struct {
	domain.AccountStore
	entered, release chan struct{}
}

func (s *delayedMCPConnect) ConnectMCP(ctx context.Context, in domain.MCPConnect) (domain.MCPTokenUpdate, error) {
	close(s.entered)
	select {
	case <-ctx.Done():
		return domain.MCPTokenUpdate{}, ctx.Err()
	case <-s.release:
	}
	return s.AccountStore.ConnectMCP(ctx, in)
}

func TestMCPTokenCodeRace(t *testing.T) {
	f := mcpBrowserFixture(t)
	form := f.exchange(f.authorize(nil))
	delayed := &delayedMCPConnect{f.auth.Accounts, make(chan struct{}), make(chan struct{})}
	f.auth.Accounts = delayed
	release := sync.OnceFunc(func() { close(delayed.release) })
	defer release()
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- f.tokenForm(tokenPath, form) }()
	select {
	case <-delayed.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first exchange did not reach grant creation")
	}
	f.tokenResult(f.tokenForm(oldTokenPath, form), 400, "invalid_grant")
	release()
	f.tokenResult(<-result, 400, "invalid_grant")
	var revoked bool
	if err := f.db.QueryRow(t.Context(), `select revoked_at is not null and not exists(select 1 from oauth_refresh_tokens) and not exists(select 1 from oauth_access_tokens where token_hash is not null) from oauth_grants`).Scan(&revoked); err != nil || !revoked {
		t.Fatal(revoked, err)
	}
}

func TestMCPTokenValidation(t *testing.T) {
	f := mcpBrowserFixture(t)
	for key, value := range map[string]string{"client_id": "bad", "code_verifier": "short", "redirect_uri": "http://localhost:1234/finish?x=1&x=2&blank=", "resource": mcpIssuer + domain.KnowledgeResource} {
		code := f.authorize(nil)
		form := f.exchange(code)
		form.Set(key, value)
		category := "invalid_grant"
		if key == "resource" {
			category = "invalid_target"
		}
		f.tokenResult(f.tokenForm(tokenPath, form), 400, category)
		f.tokenResult(f.tokenForm(tokenPath, f.exchange(code)), 400, "invalid_grant")
	}
	for _, body := range []string{"[]", "null", "{"} {
		f.tokenResult(f.expect("POST", tokenPath, body, nil, 400), 400, "invalid_request")
	}
	f.tokenResult(f.expect("POST", tokenPath, strings.Repeat("x", 1<<20+1), nil, 413), 413, "invalid_request")
	f.tokenResult(f.tokenForm(tokenPath, url.Values{}), 400, "unsupported_grant_type")
	f.tokenResult(f.tokenForm(revokePath, url.Values{}), 400, "invalid_request")
	config := &f.auth.Config
	code := f.authorize(nil)
	config.DisableOpenMCP = true
	f.tokenResult(f.tokenForm(tokenPath, f.exchange(code)), 400, "invalid_request")
	config.DisableOpenMCP = false
	raw, err := json.Marshal(map[string]any{"code": code, "grant_type": "authorization_code", "code_verifier": mcpVerifier, "client_id": f.client})
	if err != nil {
		t.Fatal(err)
	}
	pair := f.tokenResult(f.expect("POST", oldTokenPath, string(raw), nil, 200), 200, "openapi:read")
	f.tokenResult(f.tokenForm(tokenPath, f.exchange(code)), 400, "invalid_grant")
	f.request("GET", "/workspaces", pair["access_token"].(string), "", 401)
	code = f.authorize(nil)
	f.redis.FastForward(time.Minute)
	f.tokenResult(f.tokenForm(tokenPath, f.exchange(code)), 400, "invalid_grant")
	code = f.authorize(nil)
	pgtest.Exec(t, f.db, `delete from tenant_account_joins where account_id=$1`, f.owner)
	f.tokenResult(f.tokenForm(tokenPath, f.exchange(code)), 400, "invalid_grant")
}

func mintKnowledge(t *testing.T) (*mcpBrowser, string, map[string]any) {
	t.Helper()
	f := mcpBrowserFixture(t)
	f.auth.Config.KnowledgeFS = true
	f.params.Set("resource", mcpIssuer+domain.OriginalKnowledgeResource)
	f.params.Set("scope", "knowledge:read")
	id := f.mcpSpace(f.owner, "only_me", false)
	form := f.exchange(f.authorize(map[string]any{"knowledge_bases": map[string]any{"knowledge_base_ids": []string{id}}}))
	form.Set("resource", mcpIssuer+domain.OriginalKnowledgeResource)
	pair := f.tokenResult(f.tokenForm(tokenPath, form), 200, "knowledge:read")
	return f, id, pair
}

func TestMCPTokenKnowledge(t *testing.T) {
	f, id, pair := mintKnowledge(t)
	f.request("GET", "/workspaces", pair["access_token"].(string), "", 401)
	var stored string
	if err := f.db.QueryRow(t.Context(), `select control_space_id::text from knowledge_agent_grant_spaces where tenant_id=$1`, f.tenant).Scan(&stored); err != nil || stored != id {
		t.Fatal(stored, err)
	}
	refresh := url.Values{"client_id": {f.client}, "refresh_token": {pair["refresh_token"].(string)}, "grant_type": {"refresh_token"}, "resource": {mcpIssuer + domain.KnowledgeResource}}
	f.auth.Config.DisableKnowledgeMCP = true
	f.tokenResult(f.tokenForm(oldTokenPath, refresh), 400, "invalid_request")
	f.auth.Config.DisableKnowledgeMCP = false
	f.tokenResult(f.tokenForm(oldTokenPath, refresh), 200, "knowledge:read")
}

func TestMCPKnowledgeConnection(t *testing.T) {
	f, id, pair := mintKnowledge(t)
	ctx := t.Context()
	token := pair["access_token"].(string)
	conn, err := f.auth.KnowledgeBearer(ctx, token)
	if err != nil || conn.Account != f.owner || conn.Tenant != f.tenant || conn.Grant == "" || conn.Kind != "oauth" || conn.Client == "" || !slices.Equal(conn.Controls, []string{id}) {
		t.Fatal(conn, err)
	}
	for _, bad := range []string{"dfoa_missing", f.oauth(f.owner, "dfoa_", "openapi:read", f.tenant).secret, f.oauth(f.owner, "dfok_", "", "").secret, f.pat("all", "all")} {
		if _, err = f.auth.KnowledgeBearer(ctx, bad); !errors.Is(err, domain.ErrKnowledgeToken) {
			t.Error(err)
		}
	}
	check := func(control string, expected ...string) {
		t.Helper()
		got, err := f.auth.AllowedKnowledge(ctx, conn, control)
		if err != nil || !slices.Equal(got, expected) {
			t.Error(got, expected, err)
		}
	}
	check("", id)
	check(id, id)
	check(f.mcpSpace(f.owner, "all_team_members", false))
	pgtest.Exec(t, f.db, `insert into knowledge_fs_external_access_policies(tenant_id,control_space_id,personal_agent_enabled) values($1,$2,false)`, f.tenant, id)
	check(id)
	pgtest.Exec(t, f.db, `delete from knowledge_fs_external_access_policies where tenant_id=$1`, f.tenant)
	check("", id)
	pgtest.Exec(t, f.db, `update knowledge_fs_control_spaces set owner_account_id=gen_random_uuid() where id=$1`, id)
	check(id)
	pgtest.Exec(t, f.db, `insert into knowledge_agent_workspace_settings(tenant_id,enabled) values($1,false)`, f.tenant)
	if _, err = f.auth.KnowledgeBearer(ctx, token); !errors.Is(err, domain.ErrKnowledgeAccessOff) {
		t.Fatal(err)
	}
	pgtest.Exec(t, f.db, `delete from knowledge_agent_workspace_settings where tenant_id=$1`, f.tenant)
	refresh := url.Values{"client_id": {f.client}, "refresh_token": {pair["refresh_token"].(string)}, "grant_type": {"refresh_token"}, "resource": {mcpIssuer + domain.KnowledgeResource}}
	rotated := f.tokenResult(f.tokenForm(oldTokenPath, refresh), 200, "knowledge:read")
	if _, err = f.auth.KnowledgeBearer(ctx, token); !errors.Is(err, domain.ErrKnowledgeToken) {
		t.Fatal("old token", err)
	}
	fresh := rotated["access_token"].(string)
	if _, err = f.auth.KnowledgeBearer(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, f.db, `delete from tenant_account_joins where account_id=$1 and tenant_id=$2`, f.owner, f.tenant)
	if _, err = f.auth.KnowledgeBearer(ctx, fresh); !errors.Is(err, domain.ErrKnowledgeToken) {
		t.Fatal("former member", err)
	}
}
