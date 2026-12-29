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

func TestOpenOAuthScopes(t *testing.T) {
	f := openTest(t)
	other := uuid.NewString()
	pgtest.Exec(t, f.db, "INSERT INTO tenants(id,name) VALUES($1,'Other')", other)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(id,tenant_id,account_id,role,current) VALUES(gen_random_uuid(),$1,$2,'normal',false)", other, f.owner)
	device := f.oauth(f.owner, "dfok_", "", "")
	read := f.oauth(f.owner, "dfoa_", "openapi:read", other)
	external := f.oauth("", "dfoe_", "", "")
	f.request("GET", "/workspaces", external.secret, "", 403)
	data := payload(f.request("GET", "/account", device.secret, "", 200))
	if data["default_workspace_id"] != f.tenant || len(data["workspaces"].([]any)) != 2 {
		t.Fatal(data)
	}
	if err := payload(f.request("GET", "/account", read.secret, "", 403)); err["message"] != "insufficient_scope" {
		t.Fatal(err)
	}
	list := payload(f.request("GET", "/workspaces", read.secret, "", 200))
	if list["total"] != float64(1) || list["data"].([]any)[0].(map[string]any)["id"] != other {
		t.Fatal(list)
	}
	if err := payload(f.request("GET", "/workspaces/"+f.tenant, read.secret, "", 403)); err["message"] != "workspace_not_granted" {
		t.Fatal(err)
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
	challenge := f.request("POST", path, read.secret, "", 403).Header().Get("WWW-Authenticate")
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
