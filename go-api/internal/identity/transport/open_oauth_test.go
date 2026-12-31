package transport_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type oauthLogin struct{ secret, id, digest, grant string }

func (f *openFixture) oauth(owner, prefix, scope, tenant string) oauthLogin {
	f.t.Helper()
	key := oauthLogin{id: uuid.NewString(), secret: prefix + uuid.NewString()}
	key.digest = fmt.Sprintf("%x", sha256.Sum256([]byte(key.secret)))
	if scope != "" {
		key.grant = uuid.NewString()
		pgtest.Exec(f.t, f.db, `INSERT INTO oauth_grants(id,account_id,tenant_id,kind,resource,name,scope)
 VALUES($1,$2,NULLIF($3,'')::uuid,'oauth',$4,'MCP',$5)`, key.grant, owner, tenant, domain.OpenAPIResource, scope)
	}
	pgtest.Exec(f.t, f.db, `INSERT INTO oauth_access_tokens(id,account_id,subject_email,client_id,prefix,device_label,token_hash,expires_at,grant_id)
 VALUES ($1,NULLIF($2,'')::uuid,'owner@example.test','difyctl',$3,'Local',$4,now()+interval '1 day',NULLIF($5,'')::uuid)`, key.id, owner, prefix, key.digest, key.grant)
	return key
}

func (f *openFixture) addMembership() string {
	f.t.Helper()
	other := uuid.NewString()
	pgtest.Exec(f.t, f.db, "INSERT INTO tenants(id,name) VALUES($1,'Other')", other)
	pgtest.Exec(f.t, f.db, "INSERT INTO tenant_account_joins(id,tenant_id,account_id,role,current) VALUES(gen_random_uuid(),$1,$2,'normal',false)", other, f.owner)
	return other
}

// spec: openapi-auth/full-scope-satisfies-a-route-scope
// spec: openapi-auth/operation-that-needs-the-full-scope
// spec: openapi-auth/read-only-sign-in-calls-a-write-operation
// spec: openapi-auth/sign-in-for-one-workspace
// spec: openapi-auth/sign-in-with-write-access
func TestOpenOAuthScopes(t *testing.T) {
	f := openTest(t)
	other := f.addMembership()
	device := f.oauth(f.owner, "dfok_", "", "")
	read := f.oauth(f.owner, "dfoa_", "openapi:read", other)
	external := f.oauth("", "dfoe_", "", "")
	f.request("GET", "/workspaces", external.secret, "", 403)
	data := payload(f.request("GET", "/account", device.secret, "", 200))
	if data["default_workspace_id"] != f.tenant || len(data["workspaces"].([]any)) != 2 {
		t.Fatal(data)
	}
	for _, scope := range []string{"openapi:read", "openapi:write"} {
		token := f.oauth(f.owner, "dfoa_", scope, "")
		r := f.request("DELETE", "/account/sessions/self", token.secret, "", 403)
		if payload(r)["message"] != "insufficient_scope" || r.Header().Get("WWW-Authenticate") != "" {
			t.Fatal(r.Body, r.Header())
		}
	}
	if err := payload(f.request("GET", "/account", read.secret, "", 403)); err["message"] != "insufficient_scope" {
		t.Fatal(err)
	}
	list := payload(f.request("GET", "/workspaces", read.secret, "", 200))
	if list["total"] != float64(1) || list["data"].([]any)[0].(map[string]any)["id"] != other {
		t.Fatal(list)
	}
	denied := f.request("GET", "/workspaces/"+f.tenant, read.secret, "", 403)
	if payload(denied)["message"] != "workspace_not_granted" || denied.Header().Get("WWW-Authenticate") != "" {
		t.Fatal(denied.Body, denied.Header())
	}
	f.request("GET", "/workspaces/bad", device.secret, "", 404)
	f.request("GET", "/workspaces/"+other, read.secret, "", 200)
	f.auth.Config.DisableOpenMCP = true
	f.request("GET", "/workspaces", read.secret, "", 401)
	f.request("GET", "/workspaces", device.secret, "", 200)
	f.auth.Config.DisableOpenMCP = false
	path := "/workspaces/" + other + ":switch"
	f.request("POST", "/workspaces/"+other, device.secret, "", 404)
	f.request("POST", path, f.pat("all", "all"), "", 403)
	f.auth.Config.ServiceAPIURL = "https://api.example.test/base/"
	refusal := f.request("POST", path, read.secret, "", 403)
	if payload(refusal)["message"] != "insufficient_scope" {
		t.Fatal(refusal.Body)
	}
	challenge := refusal.Header().Get("WWW-Authenticate")
	if challenge != `Bearer resource_metadata="https://api.example.test/base/.well-known/oauth-protected-resource/openapi/v1/mcp", scope="openapi:write", error="insufficient_scope"` {
		t.Fatal(challenge)
	}
	current := func(want string) {
		t.Helper()
		if x := payload(f.expect("GET", "/identity", "", f.jar, 200)); x["tenant"] != want {
			t.Fatal("Console:", x)
		}
		if x := payload(f.request("GET", "/account", device.secret, "", 200)); x["default_workspace_id"] != want {
			t.Fatal("OpenAPI:", x)
		}
	}
	current(f.tenant)
	pgtest.Exec(t, f.db, "UPDATE oauth_grants SET scope='openapi:write' WHERE id=$1", read.grant)
	f.request("GET", "/workspaces/"+other, read.secret, "", 200)
	f.request("POST", path, read.secret, "", 412, "stale")
	current(f.tenant)
	if x := payload(f.request("POST", path, read.secret, "", 200, f.hash)); x["id"] != other || x["role"] != "normal" {
		t.Fatal(x)
	}
	current(other)
	pgtest.Exec(t, f.db, "UPDATE oauth_grants SET revoked_at=now() WHERE id=$1", read.grant)
	f.request("GET", "/workspaces", read.secret, "", 401)
	f.request("POST", "/workspaces/"+f.tenant+":switch", device.secret, "", 200)
	current(f.tenant)
	pgtest.Exec(t, f.db, "UPDATE accounts SET status='banned' WHERE id=$1", f.owner)
	if r := f.request("GET", "/workspaces", device.secret, "", 401); !strings.Contains(r.Body.String(), "account is not active") {
		t.Fatal(r.Body)
	}
}

type openEnterprise struct {
	commercial.CommunityPorts
	status string
}

func (e openEnterprise) SystemInfo(context.Context) (map[string]any, error) {
	return map[string]any{"License": map[string]any{"status": e.status}}, nil
}

func TestOpenLicensePrecedesBearer(t *testing.T) {
	f := openTest(t)
	cfg := &f.auth.Config
	cfg.Edition, cfg.EnterpriseEnabled, cfg.DisableBearer = "ENTERPRISE", true, true
	f.auth.Enterprise = openEnterprise{status: "expired"}
	if data := payload(f.request("GET", "/account", "", "", 403)); data["message"] != "license_invalid" {
		t.Fatal(data)
	}
	if d := payload(f.request("GET", "/_version", "", "", 200)); d["edition"] != "ENTERPRISE" {
		t.Fatal(d)
	}
	f.auth.Enterprise = openEnterprise{status: "active"}
	f.request("GET", "/account", "", "", 503)
	cfg.DisableBearer = false
	f.request("GET", "/account", "", "", 401)
}

func TestOpenSessionOwnership(t *testing.T) {
	f := openTest(t)
	const path = "/account/sessions"
	me := f.oauth(f.owner, "dfoa_", "", "")
	second := f.oauth(f.owner, "dfok_", "", "")
	expired := f.oauth(f.owner, "dfoa_", "", "")
	pgtest.Exec(t, f.db, "UPDATE oauth_access_tokens SET expires_at=now() WHERE id=$1", expired.id)
	pgtest.Exec(t, f.db, "UPDATE oauth_access_tokens SET created_at='2025-03-03 10:00:00.230000+08' WHERE id=$1", second.id)
	outside := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO accounts(id,name,email,status) VALUES($1,'Outside','outside@example.org','active')", outside)
	foreign := f.oauth(outside, "dfoa_", "", "")
	pat := f.pat("all", "all")
	for _, key := range []string{pat, f.oauth(f.owner, "dfoa_", "openapi:write", "").secret} {
		f.request("GET", path, key, "", 403)
		f.request("DELETE", path+"/self", key, "", 403)
		f.request("DELETE", path+"/"+second.id, key, "", 403)
	}
	list := f.request("GET", path, me.secret, "", 200)
	data := payload(list)
	if data["total"] != float64(3) || data["limit"] != float64(100) || strings.Contains(list.Body.String(), me.digest) || strings.Contains(list.Body.String(), me.secret) || strings.Contains(list.Body.String(), foreign.id) {
		t.Fatal("unexpected session visibility")
	}
	page := payload(f.request("GET", path+"?page=3&limit=1", me.secret, "", 200))
	row := page["data"].([]any)[0].(map[string]any)
	if row["id"] != second.id || row["prefix"] != "dfok_" || row["last_used_at"] != nil || row["created_at"] != "2025-03-03T02:00:00.230000Z" || row["device_label"] != "Local" || len(row) != 7 {
		t.Fatal(row)
	}
	f.request("GET", path+"?limit=0", me.secret, "", 422)
	for _, id := range []string{foreign.id, "bad", uuid.NewString()} {
		if data := payload(f.request("DELETE", path+"/"+id, me.secret, "", 404)); data["message"] != "session not found" {
			t.Fatal(data)
		}
	}
	bucket := "isolated:auth:token:" + second.digest
	if err := f.redis.Set(bucket, "cached"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if result := payload(f.request("DELETE", path+"/"+second.id, me.secret, "", 200)); result["status"] != "revoked" {
			t.Fatal(result)
		}
	}
	if f.redis.Exists(bucket) {
		t.Fatal("device cache retained")
	}
	f.request("GET", path, second.secret, "", 401)
	f.request("GET", path, foreign.secret, "", 200)
	f.request("DELETE", path+"/self", me.secret, "", 200)
	f.request("GET", path, me.secret, "", 401)
	f.request("GET", path, foreign.secret, "", 200)
}

func TestOpenSessionGrantRollback(t *testing.T) {
	f := openTest(t)
	me := f.oauth(f.owner, "dfoa_", "", "")
	connection := f.oauth(f.owner, "dfoa_", "openapi:read", f.tenant)
	path := "/account/sessions/" + connection.id
	pgtest.Exec(t, f.db, `INSERT INTO oauth_refresh_tokens(id,grant_id,token_hash,expires_at) VALUES(gen_random_uuid(),$1,'refresh',now()+interval '1 day')`, connection.grant)
	check := func(live bool) {
		t.Helper()
		var grant, token, refresh bool
		err := f.db.QueryRow(t.Context(), `SELECT g.revoked_at IS NULL,k.revoked_at IS NULL AND k.token_hash IS NOT NULL,
 EXISTS(SELECT 1 FROM oauth_refresh_tokens r WHERE r.grant_id=g.id)
 FROM oauth_grants g JOIN oauth_access_tokens k ON k.grant_id=g.id WHERE k.id=$1`, connection.id).Scan(&grant, &token, &refresh)
		if err != nil || grant != live || token != live || refresh != live {
			t.Fatal(grant, token, refresh, err)
		}
	}
	pgtest.Exec(t, f.db, "ALTER TABLE oauth_access_tokens ADD CONSTRAINT require_live CHECK (revoked_at IS NULL)")
	f.request("DELETE", path, me.secret, "", 503)
	check(true)
	f.request("GET", "/workspaces", connection.secret, "", 200)
	pgtest.Exec(t, f.db, "ALTER TABLE oauth_access_tokens DROP CONSTRAINT require_live")
	f.request("DELETE", path, me.secret, "", 200)
	check(false)
	f.request("GET", "/workspaces", connection.secret, "", 401)
	f.request("GET", "/workspaces", me.secret, "", 200)
}

// spec: openapi-auth/credential-issued-for-another-mcp-server
func TestOpenRejectsKnowledgeSignIn(t *testing.T) {
	f := openTest(t)
	for _, prefix := range []string{"dfok_", "dfoa_"} {
		key := f.oauth(f.owner, prefix, "knowledge:read", f.tenant)
		pgtest.Exec(t, f.db, "UPDATE oauth_grants SET resource=$2 WHERE id=$1", key.grant, domain.KnowledgeResource)
		for _, resp := range []map[string]any{
			payload(f.request("GET", "/workspaces", key.secret, "", 401)),
			payload(f.request("POST", "/mcp", key.secret, listOpen, 401)),
		} {
			if resp["message"] != "invalid bearer" {
				t.Fatal(prefix, resp)
			}
		}
	}
}

// spec: openapi-auth/sign-in-for-every-workspace
func TestOpenGrantMemberships(t *testing.T) {
	f := openTest(t)
	outsider := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO tenants(id,name) VALUES($1,'Outside')", outsider)
	key := f.oauth(f.owner, "dfoa_", "openapi:read", "").secret
	page := payload(f.request("GET", "/workspaces", key, "", 200))
	if page["total"] != float64(1) || page["data"].([]any)[0].(map[string]any)["id"] != f.tenant {
		t.Fatal(page)
	}
	if denied := payload(f.request("GET", "/workspaces/"+outsider, key, "", 404)); denied["message"] != "workspace not found" {
		t.Fatal(denied)
	}
}
