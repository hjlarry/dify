package transport_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const consentPath = "/console/api/mcp/authorize"
const mcpIssuer = "https://api.example/edge"
const mcpRedirect = "http://localhost:4321/finish?x=1&x=2&blank="
const mcpVerifier = "local-test-authorization-code-verifier-must-be-long"

type mcpBrowser struct {
	*openFixture
	client string
	params url.Values
}

func mcpBrowserFixture(t *testing.T) *mcpBrowser {
	t.Helper()
	f := openTest(t)
	cfg := &f.auth.Config
	cfg.ServiceAPIURL = mcpIssuer + "/"
	cfg.MCPRegistrationPerIP = 20
	cfg.MCPRegistrationGlobal = 400
	registration := `{"client_name":"Client","redirect_uris":["http://localhost:1234/finish?x=1&x=2&blank="]}`
	client := payload(f.expect("POST", registrationPath, registration, nil, 201))["client_id"].(string)
	challenge := sha256.Sum256([]byte(mcpVerifier))
	return &mcpBrowser{f, client, url.Values{
		"response_type": {"code"}, "client_id": {client}, "redirect_uri": {mcpRedirect},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"scope": {"openapi:write openapi:read openapi:write"}, "state": {"a/b #c"},
	}}
}

func (f *mcpBrowser) page(status int) map[string]any {
	f.t.Helper()
	return payload(f.expect("GET", consentPath+"?"+f.params.Encode(), "", f.jar, status))
}

func (f *mcpBrowser) decisionBody(changes map[string]any) string {
	f.t.Helper()
	body := map[string]any{"approve": true, "workspace_id": f.tenant}
	for k, v := range f.params {
		body[k] = v[0]
	}
	for k, v := range changes {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}

func (f *mcpBrowser) decide(changes map[string]any, status int) map[string]any {
	f.t.Helper()
	return payload(f.expect("POST", consentPath, f.decisionBody(changes), f.jar, status))
}

func (f *mcpBrowser) authorize(changes map[string]any) string {
	f.t.Helper()
	redirect := f.decide(changes, 200)["redirect_to"].(string)
	target, err := url.Parse(redirect)
	if err != nil || target.Query().Get("iss") != mcpIssuer || target.Query().Get("state") != f.params.Get("state") || !strings.HasPrefix(redirect, mcpRedirect+"&iss=") {
		f.t.Fatal("unexpected OAuth redirect", err)
	}
	code := target.Query().Get("code")
	if len(code) != 43 {
		f.t.Fatal("missing authorization code")
	}
	return code
}

func (f *mcpBrowser) payload(code string) map[string]any {
	f.t.Helper()
	key := fmt.Sprintf("isolated:authorization_server:code:%x", sha256.Sum256([]byte(code)))
	raw, err := f.redis.Get(key)
	var data map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &data) != nil || f.redis.TTL(key) != time.Minute || strings.Contains(raw, code) || len(data) != 10 {
		f.t.Fatal("invalid authorization document", err)
	}
	return data
}

// spec: knowledge-agent-access/deny
// spec: knowledge-agent-access/invalid-or-expired-request
// spec: knowledge-agent-access/workspace-changed-after-the-consent-page-opened
// spec: knowledge-agent-access/loopback-port-differs
// spec: knowledge-agent-access/registration-turned-off
func TestMCPConsent(t *testing.T) {
	f := mcpBrowserFixture(t)
	page := f.page(200)
	if !reflect.DeepEqual(page["form"], map[string]any{"reaches": []any{"workspace", "all"}}) || page["knowledge_bases"] != nil || len(page) != 6 || page["workspace"].(map[string]any)["id"] != f.tenant ||
		!reflect.DeepEqual(page["client"], map[string]any{"kind": "dcr", "name": "Client", "redirect_host": "localhost:4321"}) ||
		!reflect.DeepEqual(page["scopes"], []any{"openapi:read", "openapi:write"}) {
		t.Fatal(page)
	}
	for key, bad := range map[string]string{"response_type": "token", "client_id": "other", "redirect_uri": "http://localhost:4321/other", "code_challenge_method": "plain", "code_challenge": "short", "scope": "openapi:read knowledge:read", "resource": "https://other.example/openapi/v1/mcp", "state": strings.Repeat("x", 1025)} {
		previous := f.params.Get(key)
		f.params.Set(key, bad)
		f.page(422)
		if previous == "" {
			f.params.Del(key)
		} else {
			f.params.Set(key, previous)
		}
	}
	f.params.Set("scope", "")
	f.page(404)
	f.params.Set("resource", mcpIssuer+domain.OpenAPIResource+"/")
	if p := f.page(200); !reflect.DeepEqual(p["scopes"], []any{"openapi:read"}) {
		t.Fatal(p)
	}
	if p := f.decide(map[string]any{"approve": false, "workspace_id": "previous"}, 200); p["redirect_to"] != mcpRedirect+"&iss=https%3A%2F%2Fapi.example%2Fedge&state=a%2Fb+%23c&error=access_denied" {
		t.Fatal(p)
	}
	if p := f.decide(map[string]any{"workspace_id": "previous"}, 409); p["code"] != "workspace_changed" {
		t.Fatal(p)
	}
	for _, changes := range []map[string]any{{"scopes": []string{}}, {"scopes": []string{"knowledge:read"}}, {"reach": "unknown"}, {"approve": nil}, {"workspace_id": nil}, {"knowledge_bases": map[string]any{"knowledge_base_ids": []string{"bad"}}}} {
		f.decide(changes, 422)
	}
	for _, key := range f.redis.Keys() {
		if strings.Contains(key, "authorization_server:code:") {
			t.Fatal("code issued for invalid decision")
		}
	}
	d := f.payload(f.authorize(nil))
	if d["tenant_id"] != f.tenant || d["account_id"] != f.owner || d["client_id"] != f.client || d["resource_path"] != domain.OpenAPIResource || d["limits"] != nil || !reflect.DeepEqual(d["scopes"], []any{"openapi:read"}) {
		t.Fatal(d)
	}
	all := f.payload(f.authorize(map[string]any{"reach": "all", "scopes": []string{"openapi:write", "openapi:read", "openapi:write"}}))
	if all["tenant_id"] != nil || !reflect.DeepEqual(all["scopes"], []any{"openapi:read", "openapi:write"}) {
		t.Fatal(all)
	}
	f.rejectNonBrowser(consentPath, f.decisionBody(nil))
	f.auth.Config.DisableOAuthRegistration = true
	if p := f.decide(nil, 422); p["code"] != "invalid_client" {
		t.Fatal(p)
	}
}

func (f *openFixture) rejectNonBrowser(path, body string) {
	t := f.t
	t.Helper()
	old := f.auth.Config.AdminAPIKey
	defer func() { f.auth.Config.AdminAPIKey = old }()
	f.auth.Config.AdminAPIKey = "admin"
	for _, admin := range []bool{true, false} {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		for name, value := range f.jar {
			if !admin && strings.HasSuffix(name, "access_token") {
				r.Header.Set("Authorization", "Bearer "+value)
				continue
			}
			r.AddCookie(&http.Cookie{Name: name, Value: value})
		}
		r.Header.Set("X-CSRF-Token", f.jar[f.auth.Config.CookieName("csrf_token")])
		if admin {
			r.Header.Set("Authorization", "Bearer admin")
		}
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		if w.Code != 401 {
			t.Fatal("approved without browser", w.Code)
		}
	}
}

func knowledgeBrowser(t *testing.T) *mcpBrowser {
	t.Helper()
	f := mcpBrowserFixture(t)
	f.auth.Config.KnowledgeFS = true
	f.params.Set("scope", "knowledge:read")
	f.params.Set("resource", mcpIssuer+domain.OriginalKnowledgeResource)
	return f
}

func knowledgeChoice(ids ...string) map[string]any {
	return map[string]any{"knowledge_bases": map[string]any{"knowledge_base_ids": ids}}
}

// spec: knowledge-agent-access/deny
// spec: knowledge-agent-access/blocked-knowledge-base-in-the-picker
// spec: knowledge-agent-access/a-chosen-knowledge-base-became-unavailable
// spec: knowledge-agent-access/more-than-100-knowledge-bases
// spec: knowledge-agent-access/workspace-switched-off-during-consent
// spec: knowledge-agent-access/a-chosen-knowledge-base-has-personal-agents-turned-off
// spec: knowledge-agent-access/new-connection-while-the-workspace-switch-is-off
func TestMCPKnowledgeConsent(t *testing.T) {
	f := knowledgeBrowser(t)
	f.auth.Config.DisableOpenAPI = true
	allowed := f.mcpSpace(f.owner, "only_me", false)
	denied := f.mcpSpace(f.owner, "only_me", true)
	if page := f.page(200); page["resource"].(map[string]any)["path"] != domain.KnowledgeResource ||
		!reflect.DeepEqual(page["knowledge_bases"], map[string]any{"agent_access_enabled": true, "blocked_knowledge_base_ids": []any{denied}}) {
		t.Fatal(page)
	}
	chosen := knowledgeChoice(allowed, allowed)
	missing := f.mcpSpace(f.owner, "only_me", false)
	f.page(200)
	pgtest.Exec(t, f.db, `update knowledge_fs_control_spaces set owner_account_id=gen_random_uuid() where id=$1`, missing)
	if p := f.decide(knowledgeChoice(allowed, missing), 422); p["code"] != "invalid_knowledge_bases" || !reflect.DeepEqual(p["details"], map[string]any{"knowledge_base_ids": []any{missing}}) {
		t.Fatal(p)
	}
	ids := make([]string, 101)
	for i := range ids {
		ids[i] = allowed
	}
	f.decide(knowledgeChoice(ids[:0]...), 422)
	f.decide(knowledgeChoice(ids...), 422)
	f.decide(nil, 422)
	f.decide(map[string]any{"reach": "all"}, 422)
	if p := f.decide(knowledgeChoice(allowed, denied), 422); p["code"] != "knowledge_base_agent_access_blocked" || !reflect.DeepEqual(p["details"], map[string]any{"knowledge_base_ids": []any{denied}}) {
		t.Fatal(p)
	}
	for _, key := range f.redis.Keys() {
		if strings.Contains(key, "authorization_server:code:") {
			t.Fatal("code issued for invalid knowledge selection")
		}
	}
	code := f.payload(f.authorize(chosen))
	if code["resource_path"] != domain.KnowledgeResource || code["tenant_id"] != f.tenant || !reflect.DeepEqual(code["limits"], []any{allowed}) {
		t.Fatal(code)
	}
	pgtest.Exec(t, f.db, `insert into knowledge_agent_workspace_settings(tenant_id,enabled) values($1,false)`, f.tenant)
	if p := f.decide(chosen, 403); p["code"] != "agent_access_disabled" {
		t.Fatal(p)
	}
	if page := f.page(200); page["knowledge_bases"].(map[string]any)["agent_access_enabled"] != false {
		t.Fatal(page)
	}
	if p := f.decide(map[string]any{"approve": false}, 200); p["redirect_to"] != mcpRedirect+"&iss=https%3A%2F%2Fapi.example%2Fedge&state=a%2Fb+%23c&error=access_denied" {
		t.Fatal(p)
	}
}

func TestMCPConsentLimit(t *testing.T) {
	f := mcpBrowserFixture(t)
	pgtest.Exec(t, f.db, `insert into oauth_grants(id,tenant_id,account_id,kind,resource,name,scope,client_ref)
 select gen_random_uuid(),$1,$2,'oauth',$3,'agent','openapi:read',gen_random_uuid() from generate_series(1,50)`, f.tenant, f.owner, domain.OpenAPIResource)
	if p := f.decide(nil, 409); p["code"] != "sign_in_limit_reached" || !reflect.DeepEqual(p["details"], map[string]any{"limit": float64(50)}) {
		t.Fatal(p)
	}
	pgtest.Exec(t, f.db, `update oauth_grants set client_ref=(select id from oauth_clients where client_id=$1) where id=(select id from oauth_grants limit 1)`, f.client)
	f.authorize(nil)
	f.decide(map[string]any{"reach": "all"}, 409)
}
