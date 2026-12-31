package transport_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: knowledge-agent-access/switch-the-workspace-off-and-on
// spec: knowledge-agent-access/browser-page-from-another-site
// spec: knowledge-agent-access/allowed-origins
// spec: knowledge-agent-access/oversized-body
// spec: knowledge-agent-access/no-token
// spec: knowledge-agent-access/feature-disabled
// spec: knowledge-agent-access/messages-notifications-and-other-methods
func TestMCPKnowledgeHTTP(t *testing.T) {
	f := openTest(t)
	cfg := &f.auth.Config
	cfg.ServiceAPIURL = "https://api.example.org/service"
	cfg.KnowledgeFS = true
	id := f.mcpSpace(f.owner, "only_me", false)
	created := payload(f.expect("POST", knowledgeTokens, fmt.Sprintf(`{"name":"MCP","knowledge_base_ids":[%q]}`, id), f.jar, 201))
	token := created["token"].(string)
	calls := 0
	c := transport.Console{Auth: f.auth}
	c.RegisterKnowledgeMCP(f.mux, func(w http.ResponseWriter, r *http.Request, conn domain.KnowledgeConnection, console string, body []byte) {
		if console != cfg.ConsoleWebURL && cfg.ConsoleWebURL != "" || conn.Account != f.owner || conn.Tenant != f.tenant || len(conn.Controls) != 1 || conn.Controls[0] != id || string(body) != "{}" {
			t.Error("connection mismatch")
		}
		calls++
		w.WriteHeader(202)
	})
	for _, path := range []string{domain.OriginalKnowledgeResource, domain.KnowledgeResource} {
		send := func(method, origin, bearer, body string, status int) *httptest.ResponseRecorder {
			t.Helper()
			src := strings.NewReader(body)
			req := httptest.NewRequest(method, "https://api.example.org"+path, src)
			if origin != "" {
				req.Header.Set("Origin", origin)
			}
			if bearer != "" {
				req.Header.Set("Authorization", "Bearer "+bearer)
			}
			if len(body) > 256 {
				req.ContentLength = -1
			}
			w := httptest.NewRecorder()
			f.handler.ServeHTTP(w, req)
			if status == 413 && len(body)-src.Len() > (1<<20)+1 {
				t.Fatal("oversized request read past limit")
			}
			if w.Code != status {
				t.Fatalf("%s %s %s %d want %d %.220s", method, path, origin, w.Code, status, w.Body)
			}
			return w
		}
		cfg.DisableKnowledgeMCP = true
		for _, method := range []string{"GET", "DELETE"} {
			w := send(method, "", "", "", 405)
			if w.Header().Get("Allow") != "POST" || payload(w)["error"] != "method_not_allowed" {
				t.Fatal(w.Header(), w.Body)
			}
		}
		send("POST", "https://wrong", "", "", 403)
		send("POST", "", "", "", 404)
		cfg.DisableKnowledgeMCP = false
		cfg.DisableOpenAPI = true
		cfg.KnowledgeFS = false
		send("POST", "", "", "", 404)
		cfg.KnowledgeFS = true
		send("POST", "http://localhost:8000", token, "{}", 403)
		send("POST", "https://api.example.org/service", token, "{}", 403)
		for _, value := range []string{"", "not-a-token"} {
			w := send("POST", "", value, "", 401)
			header := w.Header().Get("WWW-Authenticate")
			if !strings.Contains(header, `resource_metadata="https://api.example.org/service/.well-known/oauth-protected-resource`+path+`", scope="knowledge:read"`) || strings.Contains(header, "invalid_token") != (value != "") {
				t.Fatal(header, w.Body)
			}
		}
		send("POST", "https://api.example.org/", token, "{}", 202)
		send("POST", "https://studio.example.org", token, "{}", 202)
		send("POST", "", token, strings.Repeat(" ", 2<<20), 413)
		cfg.ServiceAPIURL = ""
		cfg.ConsoleWebURL = ""
		send("POST", "http://[::1]:19000", token, "{}", 202)
		send("POST", "https://localhost", token, "{}", 403)
		send("POST", "http://localhost.attacker.test", token, "{}", 403)
		cfg.ServiceAPIURL = "https://api.example.org/service"
		cfg.ConsoleWebURL = "https://studio.example.org"
		pgtest.Exec(t, f.db, `INSERT INTO knowledge_agent_workspace_settings(tenant_id,enabled) VALUES($1,false) ON CONFLICT(tenant_id) DO UPDATE SET enabled=false`, f.tenant)
		disabled := send("POST", "", token, "{}", 403)
		if payload(disabled)["error"] != "agent_access_disabled" || disabled.Header().Get("WWW-Authenticate") != "" {
			t.Fatal(disabled.Body)
		}
		pgtest.Exec(t, f.db, `UPDATE knowledge_agent_workspace_settings SET enabled=true WHERE tenant_id=$1`, f.tenant)
	}
	if calls != 6 {
		t.Fatal(calls)
	}
}

// spec: knowledge-agent-access/a-connection-exceeds-its-minute-budget
// spec: knowledge-agent-access/one-busy-connection-does-not-slow-another
// spec: knowledge-agent-access/browser-page-from-another-site
// spec: knowledge-agent-access/default-limit-and-switching-it-off
// spec: knowledge-agent-access/revoked-or-unknown-token
func TestMCPKnowledgeRateLimits(t *testing.T) {
	f := openTest(t)
	f.auth.Config.KnowledgeFS = true
	id := f.mcpSpace(f.owner, "only_me", false)
	issue := func() map[string]any {
		return payload(f.expect("POST", knowledgeTokens, fmt.Sprintf(`{"name":"MCP","knowledge_base_ids":[%q]}`, id), f.jar, 201))
	}
	first, second := issue()["token"].(string), issue()["token"].(string)
	calls := 0
	c := transport.Console{Auth: f.auth}
	c.RegisterKnowledgeMCP(f.mux, func(w http.ResponseWriter, r *http.Request, conn domain.KnowledgeConnection, console string, body []byte) {
		calls++
		w.WriteHeader(202)
	})
	send := func(token, origin string, status int) {
		t.Helper()
		before := calls
		req := httptest.NewRequest("POST", domain.KnowledgeResource, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, req)
		if w.Code != status || (calls == before+1) != (status == 202) {
			t.Fatalf("want %d, got %d after %d calls", status, w.Code, calls)
		}
		if status == 429 {
			delay, err := strconv.Atoi(w.Header().Get("Retry-After"))
			if err != nil || delay < 1 || delay > 60 || payload(w)["code"] != "too_many_requests" {
				t.Fatal(w.Header(), w.Body)
			}
		}
		if status == 403 && payload(w)["error"] != "forbidden_origin" {
			t.Fatal(w.Body)
		}
	}
	t.Setenv("OPENAPI_RATE_LIMIT_PER_TOKEN", "")
	f.auth.Config.OpenAPIPerMinute = config.LoadFromEnv().OpenAPIPerMinute
	send(first, "https://other.example", 403)
	for range 500 {
		send(first, "", 202)
	}
	send(first, "", 429)
	send(second, "", 202)
	// The sliding window uses application Unix seconds. Age just the oldest
	// request so one slot becomes available before the Redis key expires.
	key := "isolated:rl:token_id:token:" + domain.OAuthDigest(first)
	members, err := f.redis.ZMembers(key)
	if err != nil || len(members) != 500 {
		t.Fatal(len(members), err)
	}
	if _, err := f.redis.ZAdd(key, float64(time.Now().Unix()-60), members[0]); err != nil {
		t.Fatal(err)
	}
	send(first, "", 202)
	send(first, "", 429)
	f.auth.Config.OpenAPIPerMinute = 1
	revoked := issue()
	f.expect("DELETE", knowledgeAgent+"/grants/"+revoked["grant"].(map[string]any)["id"].(string), "", f.jar, 204)
	for _, value := range []string{revoked["token"].(string), "dfoa_unknown", "another"} {
		send(value, "", 401)
		send(value, "", 429)
	}
	send(second, "", 429)
	t.Setenv("OPENAPI_RATE_LIMIT_PER_TOKEN", "0")
	f.auth.Config.OpenAPIPerMinute = config.LoadFromEnv().OpenAPIPerMinute
	for range 2 {
		send(second, "", 202)
		send("dfoa_unknown", "", 401)
	}
}
