package transport_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: knowledge-agent-access/why-a-connection-ended
// spec: knowledge-agent-access/agent-revokes-its-own-token
// spec: knowledge-agent-access/refresh-rotates-both-tokens
// spec: knowledge-agent-access/refresh-token-used-twice
// spec: knowledge-agent-access/authorization-code-replayed
func TestMCPGrantAudit(t *testing.T) {
	f := knowledgeBrowser(t)
	id := f.mcpSpace(f.owner, "only_me", false)
	var log bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&log, nil)))
	defer slog.SetDefault(previous)
	var expected []string
	created := func(prefix, kind, grant string) {
		expected = append(expected, prefix+".grant_created "+kind+" "+grant)
	}
	ended := func(prefix, reason, grant string) {
		expected = append(expected, prefix+".grant_revoked "+reason+" "+grant)
	}
	const knowledge = "knowledge_agent"
	body := fmt.Sprintf(`{"name":"Private name","knowledge_base_ids":[%q]}`, id)
	pgtest.Exec(t, f.db, `ALTER TABLE knowledge_agent_grant_spaces ADD CONSTRAINT fail_link CHECK(false) NOT VALID`)
	f.expect("POST", knowledgeTokens, body, f.jar, 503)
	pgtest.Exec(t, f.db, `ALTER TABLE knowledge_agent_grant_spaces DROP CONSTRAINT fail_link`)
	personal := payload(f.expect("POST", knowledgeTokens, body, f.jar, 201))
	grant := personal["grant"].(map[string]any)["id"].(string)
	created(knowledge, "personal", grant)
	f.expect("DELETE", knowledgeAgent+"/grants/"+grant, "", f.jar, 204)
	ended(knowledge, "disconnected", grant)

	signIn := func() (string, url.Values, map[string]any) {
		t.Helper()
		form := f.exchange(f.authorize(knowledgeChoice(id)))
		pair := f.tokenResult(f.tokenForm(tokenPath, form), 200, "knowledge:read")
		conn, err := f.auth.KnowledgeBearer(t.Context(), pair["access_token"].(string))
		if err != nil {
			t.Fatal(err)
		}
		created(knowledge, "oauth", conn.Grant)
		return conn.Grant, form, pair
	}
	old, _, _ := signIn()
	next, form, _ := signIn()
	ended(knowledge, "replaced", old)
	f.tokenResult(f.tokenForm(tokenPath, form), 400, "invalid_grant")
	ended(knowledge, "authorization_code_replayed", next)
	refreshGrant, _, tokens := signIn()
	refresh := url.Values{"client_id": {f.client}, "grant_type": {"refresh_token"}, "refresh_token": {tokens["refresh_token"].(string)}}
	rotated := f.tokenResult(f.tokenForm(tokenPath, refresh), 200, "knowledge:read")
	if rotated["access_token"] == tokens["access_token"] || rotated["refresh_token"] == tokens["refresh_token"] {
		t.Fatal("unchanged token after refresh")
	}
	f.tokenResult(f.tokenForm(tokenPath, refresh), 400, "invalid_grant")
	ended(knowledge, "refresh_token_reused", refreshGrant)
	if _, err := f.auth.KnowledgeBearer(t.Context(), rotated["access_token"].(string)); err != domain.ErrKnowledgeToken {
		t.Fatal("rotated token survived refresh reuse", err)
	}

	for _, key := range []string{"access_token", "refresh_token"} {
		g, _, pair := signIn()
		for range 2 {
			if w := f.tokenForm(revokePath, url.Values{"token": {pair[key].(string)}}); w.Code != 200 || w.Body.Len() != 0 {
				t.Fatal("idempotent revocation", w.Code)
			}
		}
		ended(knowledge, "client_revocation", g)
		if _, err := f.auth.KnowledgeBearer(t.Context(), pair["access_token"].(string)); err != domain.ErrKnowledgeToken {
			t.Fatal("connection survived client revocation", err)
		}
	}
	// OpenAPI sign-ins use a distinct event family even on a shared endpoint.
	f.params.Set("scope", "openapi:read")
	f.params.Del("resource")
	f.issueMCP()
	g := payload(f.expect("GET", mcpList, "", f.jar, 200))["data"].([]any)[0].(map[string]any)["id"].(string)
	created("openapi_mcp", "oauth", g)
	f.expect("DELETE", mcpList+"/"+g, "", f.jar, 204)
	ended("openapi_mcp", "disconnected", g)

	var got []string
	for _, line := range bytes.Split(bytes.TrimSpace(log.Bytes()), []byte("\n")) {
		var event map[string]any
		if err := json.Unmarshal(line, &event); err != nil {
			t.Fatal(err)
		}
		msg, _ := event["msg"].(string)
		if !strings.HasPrefix(msg, "knowledge_agent.") && !strings.HasPrefix(msg, "openapi_mcp.") {
			continue
		}
		if event["audit"] != true || bytes.Contains(line, []byte("dfoa_")) || bytes.Contains(line, []byte("dfor_")) || bytes.Contains(line, []byte("Private name")) {
			t.Fatal("missing audit flag or unexpected sensitive data")
		}
		detail := event["reason"]
		if strings.HasSuffix(msg, ".grant_created") {
			if event["account_id"] != f.owner || event["tenant_id"] != f.tenant {
				t.Fatal("wrong grant scope")
			}
			detail = event["kind"]
		}
		got = append(got, fmt.Sprintf("%s %v %v", msg, detail, event["grant_id"]))
	}
	if !slices.Equal(got, expected) {
		t.Fatalf("got %v, want %v", got, expected)
	}
}
