package transport_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const accountMCP = "/console/api/account/mcp-server"
const mcpList = accountMCP + "/connections"

func TestMCPAccount(t *testing.T) {
	f := openTest(t)
	f.expect("GET", accountMCP, "", nil, 401)
	if w := f.send("GET", mcpList, "", f.jar, false); w.Code != 401 {
		t.Fatal(w.Code)
	}
	d := payload(f.expect("GET", accountMCP, "", f.jar, 200))
	if d["mcp_enabled"] != true || d["mcp_url"] != "https://studio.example.org/openapi/v1/mcp" {
		t.Fatal(d)
	}
	f.auth.Config.DisableOpenMCP = true
	f.auth.Config.ServiceAPIURL = "https://api.example/edge/"
	d = payload(f.expect("GET", accountMCP, "", f.jar, 200))
	if d["mcp_enabled"] != false || d["mcp_url"] != "https://api.example/edge/openapi/v1/mcp" {
		t.Fatal(d)
	}
	all := f.oauth(f.owner, "dfoa_", "openapi:read openapi:write", "")
	local := f.oauth(f.owner, "dfoa_", "openapi:read", f.tenant)
	knowledge := f.oauth(f.owner, "dfoa_", "knowledge:read", f.tenant)
	expired := f.oauth(f.owner, "dfoa_", "openapi:read", "")
	other := uuid.NewString()
	pgtest.Exec(t, f.db, `insert into accounts(id,name,email,status) values ($1,'Other','other@example.org','active')`, other)
	foreign := f.oauth(other, "dfoa_", "openapi:read", "")
	pgtest.Exec(t, f.db, `update oauth_grants set resource=$2 where id=$1`, knowledge.grant, domain.KnowledgeResource)
	pgtest.Exec(t, f.db, `update oauth_grants set expires_at=now() where id=$1`, expired.grant)
	pgtest.Exec(t, f.db, `update oauth_grants set created_at='2026-03-03 12:00:00.003+08',expires_at='2099-01-02 12:00:00+00',last_used_at='2026-03-04 12:00:00+00' where id=$1`, local.grant)
	pgtest.Exec(t, f.db, `update oauth_grants set created_at='2026-03-02 12:00:00+00' where id=$1`, all.grant)
	pgtest.Exec(t, f.db, `delete from tenant_account_joins where account_id=$1`, f.owner)
	w := f.expect("GET", mcpList, "", f.jar, 200)
	d = payload(w)
	rows := d["data"].([]any)
	if len(rows) != 2 || d["limit"] != float64(50) || strings.Contains(w.Body.String(), local.digest) {
		t.Fatal(d)
	}
	if !reflect.DeepEqual(rows[0], map[string]any{"id": local.grant, "name": "MCP", "workspace_id": f.tenant, "scopes": []any{"openapi:read"}, "created_at": "2026-03-03T04:00:00.003000Z", "last_used_at": "2026-03-04T12:00:00Z", "expires_at": "2099-01-02T12:00:00Z"}) {
		t.Fatal(rows[0])
	}
	if !reflect.DeepEqual(rows[1], map[string]any{"id": all.grant, "name": "MCP", "workspace_id": nil, "scopes": []any{"openapi:read", "openapi:write"}, "created_at": "2026-03-02T12:00:00Z", "last_used_at": nil, "expires_at": nil}) {
		t.Fatal(rows[1])
	}
	for _, id := range []string{"bad", uuid.NewString(), foreign.grant, knowledge.grant, local.id} {
		if got := payload(f.expect("DELETE", mcpList+"/"+id, "", f.jar, 404)); got["code"] != "connection_not_found" {
			t.Fatal(got)
		}
	}
	if res := f.expect("DELETE", mcpList+"/"+all.grant, "", f.jar, 204); res.Body.Len() != 0 {
		t.Fatal(res.Body)
	}
	f.expect("DELETE", mcpList+"/"+all.grant, "", f.jar, 404)
	if left := payload(f.expect("GET", mcpList, "", f.jar, 200))["data"].([]any); len(left) != 1 || left[0].(map[string]any)["id"] != local.grant {
		t.Fatal(left)
	}
}

func TestMCPDisconnectTransaction(t *testing.T) {
	for _, bySession := range []bool{false, true} {
		name := "connection"
		if bySession {
			name = "open-session"
		}
		t.Run(name, func(t *testing.T) {
			f := openTest(t)
			self := f.oauth(f.owner, "dfok_", "", "")
			first := f.oauth(f.owner, "dfoa_", "openapi:read", f.tenant)
			other := f.oauth(f.owner, "dfoa_", "", "")
			pgtest.Exec(t, f.db, `update oauth_access_tokens set grant_id=$1 where id=$2`, first.grant, other.id)
			pgtest.Exec(t, f.db, `insert into oauth_refresh_tokens(id,grant_id,token_hash,expires_at) values(gen_random_uuid(),$1,'refresh',now()+interval '7 days')`, first.grant)
			pgtest.Exec(t, f.db, `create function hold_refresh() returns trigger language plpgsql as $$ begin raise exception 'rollback'; end $$`)
			pgtest.Exec(t, f.db, `create trigger hold before delete on oauth_refresh_tokens for each row execute function hold_refresh()`)
			const cache = "isolated:auth:token:"
			for _, key := range []oauthLogin{self, first, other} {
				if err := f.redis.Set(cache+key.digest, "live"); err != nil {
					t.Error(err)
				}
			}
			check := func(live bool) {
				t.Helper()
				wantCode, wantTokens := 401, 0
				if live {
					wantCode, wantTokens = 200, 2
				}
				var available, refresh bool
				var tokens int
				if err := f.db.QueryRow(t.Context(), `select revoked_at is null,
       (select count(*) from oauth_access_tokens where grant_id=g.id and revoked_at is null and token_hash is not null),
       exists(select 1 from oauth_refresh_tokens where grant_id=g.id) from oauth_grants g where id=$1`, first.grant).Scan(&available, &tokens, &refresh); err != nil || available != live || refresh != live || tokens != wantTokens {
					t.Fatal(err, available, refresh, tokens)
				}
				for _, key := range []oauthLogin{first, other} {
					if f.redis.Exists(cache+key.digest) != live {
						t.Fatal("unexpected bearer cache after transaction")
					}
					f.request("GET", "/workspaces", key.secret, "", wantCode)
				}
				if !f.redis.Exists(cache + self.digest) {
					t.Fatal("unrelated session invalidated")
				}
			}
			revoke := func(code int) {
				if bySession {
					if code == 204 {
						code = 200
					}
					f.request("DELETE", "/account/sessions/"+first.id, self.secret, "", code)
				} else {
					f.expect("DELETE", mcpList+"/"+first.grant, "", f.jar, code)
				}
			}
			revoke(503)
			check(true)
			pgtest.Exec(t, f.db, `drop trigger hold on oauth_refresh_tokens`)
			revoke(204)
			check(false)
		})
	}
}
