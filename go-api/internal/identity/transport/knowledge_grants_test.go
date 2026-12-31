package transport_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const knowledgeAgent = "/console/api/knowledge-fs/agent-access"
const knowledgeTokens = knowledgeAgent + "/tokens"
const agentWorkspace = knowledgeAgent + "/workspace"

// spec: knowledge-agent-access/name-and-expiration-choices
// spec: knowledge-agent-access/narrow-a-connection
// spec: knowledge-agent-access/delete-a-personal-token
// spec: knowledge-agent-access/switch-the-workspace-off-and-on
// spec: knowledge-agent-access/revoked-personal-token
func TestMCPKnowledgePersonal(t *testing.T) {
	f := openTest(t)
	f.expect("GET", knowledgeAgent, "", nil, 401)
	f.expect("GET", knowledgeAgent, "", f.jar, 404)
	f.auth.Config.KnowledgeFS = true
	if w := f.send("POST", knowledgeTokens, "{}", f.jar, false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	a, b, blocked := f.mcpSpace(f.owner, "only_me", false), f.mcpSpace(f.owner, "all_team_members", false), f.mcpSpace(f.owner, "only_me", true)
	makeBody := func(id string) string {
		return fmt.Sprintf(`{"name":" Laptop ","knowledge_base_ids":[%q,%q,%q]}`, a, id, a)
	}
	for _, body := range []string{"{}", makeBody(""), makeBody(blocked), makeBody(uuid.NewString()), fmt.Sprintf(`{"name":"x","knowledge_base_ids":[%q],"expires_in_days":0}`, a), `{"name":"x","knowledge_base_ids":["x"],"bad":1}`} {
		f.expect("POST", knowledgeTokens, body, f.jar, 422)
	}
	f.rejectNonBrowser(knowledgeTokens, makeBody(b))
	created := f.expect("POST", knowledgeTokens, makeBody(b), f.jar, 201)
	data := payload(created)
	token := data["token"].(string)
	grant := data["grant"].(map[string]any)
	expires, err := time.Parse(time.RFC3339, grant["expires_at"].(string))
	if err != nil || time.Until(expires) < 719*time.Hour || time.Until(expires) > 720*time.Hour || grant["name"] != "Laptop" || grant["kind"] != "personal" || !strings.HasPrefix(token, "dfoa_") || grant["token_hint"] != token[len(token)-4:] || created.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(grant, err)
	}
	my := f.expect("GET", knowledgeAgent, "", f.jar, 200)
	mine := payload(my)
	listed := mine["grants"].([]any)[0].(map[string]any)
	if strings.Contains(my.Body.String(), token) || listed["account"] != nil || listed["id"] != grant["id"] || mine["blocked_knowledge_base_ids"].([]any)[0] != blocked || mine["mcp_url"] != "https://studio.example.org"+domain.KnowledgeResource {
		t.Error("personal view")
	}
	admin := payload(f.expect("GET", agentWorkspace, "", f.jar, 200))
	if admin["grants"].([]any)[0].(map[string]any)["account"].(map[string]any)["id"] != f.owner {
		t.Fatal(admin)
	}
	path := knowledgeAgent + "/grants/" + grant["id"].(string)
	auth := func(want error, n int) {
		t.Helper()
		conn, err := f.auth.KnowledgeBearer(t.Context(), token)
		if !errors.Is(err, want) || len(conn.Controls) != n {
			t.Fatal(conn, err)
		}
	}
	auth(nil, 2)
	for _, newest := range []string{a, b} {
		pgtest.Exec(t, f.db, `UPDATE knowledge_fs_control_spaces SET created_at=CASE WHEN id=$1 THEN '2026-01-02'::timestamp ELSE '2026-01-01'::timestamp END WHERE tenant_id=$2`, newest, f.tenant)
		conn, err := f.auth.KnowledgeBearer(t.Context(), token)
		if err != nil || len(conn.Controls) != 2 || conn.Controls[0] != newest {
			t.Fatal("knowledge list order", conn.Controls, err)
		}
	}
	f.request("GET", "/workspaces", token, "", 401)
	f.expect("PATCH", path, fmt.Sprintf(`{"knowledge_base_ids":[%q]}`, a), f.jar, 200)
	conn, err := f.auth.KnowledgeBearer(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string][]string{a: {a}, b: nil} {
		if got, err := f.auth.AllowedKnowledge(t.Context(), conn, id); err != nil || !slices.Equal(got, want) {
			t.Fatal("incorrect narrowed scope", got, err)
		}
	}
	f.expect("PATCH", agentWorkspace, `{"enabled":false}`, f.jar, 200)
	auth(domain.ErrKnowledgeAccessOff, 0)
	f.expect("POST", knowledgeTokens, makeBody(b), f.jar, 403)
	f.expect("PATCH", agentWorkspace, `{"enabled":true}`, f.jar, 200)
	auth(nil, 1)
	f.expect("DELETE", path, "", f.jar, 204)
	auth(domain.ErrKnowledgeToken, 0)
	f.expect("DELETE", path, "", f.jar, 404)
	if items := payload(f.expect("GET", knowledgeAgent, "", f.jar, 200))["grants"].([]any); len(items) != 0 {
		t.Fatal("revoked grant still listed")
	}
}

// spec: knowledge-agent-access/someone-else-s-connection
// spec: knowledge-agent-access/non-admin
// spec: knowledge-agent-access/member-connections-list
func TestMCPKnowledgeDelegation(t *testing.T) {
	f := knowledgeBrowser(t)
	other := uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Other','other@example.org','active')`, other)
	pgtest.Exec(t, f.db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')`, f.tenant, other)
	access := f.oauth(other, "dfoa_", "knowledge:read", f.tenant)
	pgtest.Exec(t, f.db, `UPDATE oauth_grants SET resource=$2,client_ref=(SELECT id FROM oauth_clients WHERE client_id=$3),
 last_used_at='2026-01-02 03:04:05+00' WHERE id=$1`, access.grant, domain.KnowledgeResource, f.client)
	id := f.mcpSpace(f.owner, "all_team_members", false)
	path := knowledgeAgent + "/grants/" + access.grant
	patch := fmt.Sprintf(`{"knowledge_base_ids":[%q]}`, id)
	pgtest.Exec(t, f.db, `UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1`, f.owner)
	denied := func(method, url, body string) {
		t.Helper()
		if p := payload(f.expect(method, url, body, f.jar, 403)); p["code"] != "permission_denied" {
			t.Fatal(p)
		}
	}
	denied("GET", agentWorkspace, "")
	denied("PATCH", agentWorkspace, `{"enabled":false}`)
	denied("PATCH", path, patch)
	denied("DELETE", path, "")
	data := payload(f.expect("GET", knowledgeAgent, "", f.jar, 200))
	if len(data["grants"].([]any)) != 0 {
		t.Fatal("leaked member connection")
	}
	pgtest.Exec(t, f.db, `UPDATE tenant_account_joins SET role='admin' WHERE account_id=$1`, f.owner)
	denied("PATCH", path, patch)
	items := payload(f.expect("GET", agentWorkspace, "", f.jar, 200))["grants"].([]any)
	if len(items) != 1 {
		t.Fatal(items)
	}
	g := items[0].(map[string]any)
	if g["id"] != access.grant || g["account"].(map[string]any)["id"] != other ||
		g["client_name"] != "Client" || g["last_used_at"] != "2026-01-02T03:04:05Z" || len(g["knowledge_base_ids"].([]any)) != 0 {
		t.Fatal("member grant changed", g)
	}
	f.expect("DELETE", path, "", f.jar, 204)
	if _, err := f.auth.KnowledgeBearer(t.Context(), access.secret); !errors.Is(err, domain.ErrKnowledgeToken) {
		t.Fatal(err)
	}
	f.auth.Config.DisableKnowledgeMCP = true
	f.expect("POST", knowledgeTokens, fmt.Sprintf(`{"name":"n","knowledge_base_ids":[%q]}`, id), f.jar, 404)
	if payload(f.expect("GET", knowledgeAgent, "", f.jar, 200))["available"] != false {
		t.Error("unavailable")
	}
}

// spec: knowledge-agent-access/never-expiring-token
// spec: knowledge-agent-access/lifetime-out-of-range
func TestMCPKnowledgeGrantAtomicity(t *testing.T) {
	f := openTest(t)
	f.auth.Config.KnowledgeFS = true
	a, b := f.mcpSpace(f.owner, "only_me", false), f.mcpSpace(f.owner, "only_me", false)
	body := fmt.Sprintf(`{"name":"Archive","expires_in_days":null,"knowledge_base_ids":[%q]}`, a)
	patch := fmt.Sprintf(`{"knowledge_base_ids":[%q]}`, b)
	f.expect("POST", knowledgeTokens, strings.Replace(body, "Archive", "   ", 1), f.jar, 422)
	f.expect("POST", knowledgeTokens, `{"name":"bad","knowledge_base_ids":[7]}`, f.jar, 422)
	f.expect("PATCH", agentWorkspace, `{"enabled":true,"extra":true}`, f.jar, 422)
	f.auth.Config.DisableKnowledgeMCP = true
	f.expect("POST", knowledgeTokens, body, f.jar, 404)
	f.auth.Config.DisableKnowledgeMCP = false

	// Fail the final write, after the token and its parent grant have been inserted.
	fail := func() {
		pgtest.Exec(t, f.db, `ALTER TABLE knowledge_agent_grant_spaces ADD CONSTRAINT fail_link CHECK (false) NOT VALID`)
	}
	restore := func() { pgtest.Exec(t, f.db, `ALTER TABLE knowledge_agent_grant_spaces DROP CONSTRAINT fail_link`) }
	fail()
	denied := f.expect("POST", knowledgeTokens, body, f.jar, 503)
	if strings.Contains(denied.Body.String(), "dfoa_") || strings.Contains(denied.Body.String(), "fail_link") {
		t.Fatal("failed issuance leaked token or database details")
	}
	var rows int
	err := f.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM oauth_grants WHERE account_id=$1)+(SELECT count(*) FROM oauth_access_tokens WHERE account_id=$1)`, f.owner).Scan(&rows)
	if err != nil || rows != 0 {
		t.Fatal(rows, err)
	}
	restore()
	data := payload(f.expect("POST", knowledgeTokens, body, f.jar, 201))
	grant := data["grant"].(map[string]any)
	if grant["expires_at"] != nil {
		t.Fatal("null expiry replaced by default")
	}
	path := knowledgeAgent + "/grants/" + grant["id"].(string)
	auth := func(id string) {
		t.Helper()
		conn, err := f.auth.KnowledgeBearer(t.Context(), data["token"].(string))
		if err != nil || len(conn.Controls) != 1 || conn.Controls[0] != id {
			t.Fatal(conn.Controls, err)
		}
	}
	f.expect("PATCH", path, strings.Replace(patch, "{", `{"name":"other",`, 1), f.jar, 422)
	f.expect("PATCH", path, `{"knowledge_base_ids":["missing"]}`, f.jar, 422)
	f.expect("PATCH", knowledgeAgent+"/grants/invalid", patch, f.jar, 404)
	fail()
	f.expect("PATCH", path, patch, f.jar, 503)
	auth(a)
	restore()
	f.expect("PATCH", path, patch, f.jar, 200)
	auth(b)
	g := payload(f.expect("GET", knowledgeAgent, "", f.jar, 200))["grants"].([]any)[0].(map[string]any)
	if g["expires_at"] != nil || g["id"] != grant["id"] {
		t.Fatal("never-expiring grant changed", g)
	}
	f.expect("DELETE", path, "", f.jar, 204)
	if _, err := f.auth.KnowledgeBearer(t.Context(), data["token"].(string)); !errors.Is(err, domain.ErrKnowledgeToken) {
		t.Fatal("deleted grant", err)
	}
}

// spec: knowledge-agent-access/lifetime-out-of-range
// spec: knowledge-agent-access/expired-token
// spec: knowledge-agent-access/name-and-expiration-choices
// spec: knowledge-agent-access/connection-ended-while-being-edited
func TestMCPKnowledgeTokenLifetime(t *testing.T) {
	f := openTest(t)
	f.auth.Config.KnowledgeFS = true
	a := f.mcpSpace(f.owner, "only_me", false)
	b := f.mcpSpace(f.owner, "only_me", false)
	create := func(name string, days, status int) map[string]any {
		t.Helper()
		body := fmt.Sprintf(`{"name":%q,"expires_in_days":%d,"knowledge_base_ids":[%q]}`, name, days, a)
		return payload(f.expect("POST", knowledgeTokens, body, f.jar, status))
	}
	long := strings.Repeat("知", 100)
	create(long+"识", 7, 422)
	create("token", 0, 422)
	create("token", 366, 422)
	list := func() []any {
		return payload(f.expect("GET", knowledgeAgent, "", f.jar, 200))["grants"].([]any)
	}
	if len(list()) != 0 {
		t.Fatal("invalid lifetime created a connection")
	}
	for _, days := range []int{1, 7, 365} {
		before := time.Now().UTC()
		created := create(long, days, 201)
		grant := created["grant"].(map[string]any)
		end, err := time.Parse(time.RFC3339, grant["expires_at"].(string))
		if err != nil || end.Before(before.AddDate(0, 0, days).Add(-time.Second)) || end.After(time.Now().UTC().AddDate(0, 0, days)) || grant["name"] != long {
			t.Fatal("wrong expiry or name", days, grant, err)
		}
		token := created["token"].(string)
		if _, err = f.auth.KnowledgeBearer(t.Context(), token); err != nil || len(list()) != 1 {
			t.Fatal("fresh token", err)
		}
		id := grant["id"].(string)
		pgtest.Exec(t, f.db, `UPDATE oauth_grants SET expires_at=now()-interval '1 second' WHERE id=$1`, id)
		if _, err = f.auth.KnowledgeBearer(t.Context(), token); !errors.Is(err, domain.ErrKnowledgeToken) || len(list()) != 0 {
			t.Fatal("expired token still accessible", err)
		}
		patch := fmt.Sprintf(`{"knowledge_base_ids":[%q]}`, b)
		if p := payload(f.expect("PATCH", knowledgeAgent+"/grants/"+id, patch, f.jar, 404)); p["code"] != "agent_grant_not_found" {
			t.Fatal(p)
		}
		var stored string
		if err = f.db.QueryRow(t.Context(), `SELECT control_space_id::text FROM knowledge_agent_grant_spaces WHERE grant_id=$1`, id).Scan(&stored); err != nil || stored != a {
			t.Fatal("expired grant was modified", stored, err)
		}
	}
}

// spec: knowledge-agent-access/connection-ended-while-being-edited
func TestMCPKnowledgeGrantRevokedDuringEdit(t *testing.T) {
	f, first, _ := mintKnowledge(t)
	second := f.mcpSpace(f.owner, "only_me", false)
	grants := payload(f.expect("GET", knowledgeAgent, "", f.jar, 200))["grants"].([]any)
	id := grants[0].(map[string]any)["id"].(string)
	path := knowledgeAgent + "/grants/" + id

	// End the connection between its initial ownership check and the
	// transaction replacing its selection, while RBAC validates the new base.
	policy := &knowledgeMCPPermissions{f: f.openFixture, onRead: func() {
		f.expect("DELETE", path, "", f.jar, 204)
	}}
	f.auth.Enterprise = policy
	f.auth.Config.RBACEnabled = true
	patch := fmt.Sprintf(`{"knowledge_base_ids":[%q]}`, second)
	if p := payload(f.expect("PATCH", path, patch, f.jar, 404)); p["code"] != "agent_grant_not_found" || !slices.Equal(policy.seen, []string{second}) {
		t.Fatal(p, policy.seen)
	}
	var ids []string
	if err := f.db.QueryRow(t.Context(), `SELECT array_agg(control_space_id::text) FROM knowledge_agent_grant_spaces WHERE grant_id=$1`, id).Scan(&ids); err != nil || !slices.Equal(ids, []string{first}) {
		t.Fatal("selection changed after revocation", ids, err)
	}
}
