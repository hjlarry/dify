package transport_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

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
			req := httptest.NewRequest(method, "https://api.example.org"+path, strings.NewReader(body))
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
		send("POST", "", token, strings.Repeat(" ", (1<<20)+1), 413)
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
