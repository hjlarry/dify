package acceptance_test

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func (d *deployment) openGrant(scope, tenant string) string {
	d.T.Helper()
	db := d.Storage.PG
	grant, secret := uuid.NewString(), "dfoa_"+uuid.NewString()
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(secret)))
	pgtest.Exec(d.T, db, `INSERT INTO oauth_grants(id,account_id,tenant_id,kind,resource,name,scope)
        VALUES($1,$2,$3,'oauth','/openapi/v1/mcp','Test',$4)`, grant, d.Account, tenant, scope)
	pgtest.Exec(d.T, db, `INSERT INTO oauth_access_tokens(id,account_id,subject_email,client_id,prefix,device_label,token_hash,expires_at,grant_id)
        VALUES(gen_random_uuid(),$1,'demo@example.test','difyctl','dfoa_','Local',$2,now()+interval '1 day',$3)`, d.Account, digest, grant)
	return secret
}

func TestOpenAppKeys(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	base := openPrefix + "/apps/" + app
	path := base + "/api-keys"
	admin := d.settingsToken()
	_, resources := d.personal(app)
	d.json(resources, "GET", path, nil, 403)
	read := d.openGrant("openapi:read", d.Tenant)
	d.json(read, "GET", base+"/service-api", nil, 200)
	_, headers := d.service(read, "GET", path, nil, 403)
	if !strings.Contains(headers.Get("WWW-Authenticate"), "openapi:write") {
		t.Fatal("credential list must require the write grant")
	}
	d.json(read, "POST", path, nil, 403)
	write := d.openGrant("openapi:write", d.Tenant)
	key := d.json(write, "POST", path, nil, 201)
	secret := key["token"].(string)
	if len(key) != 4 || !strings.HasPrefix(secret, "app-") {
		t.Fatal("unexpected key shape")
	}
	keys := d.json(admin, "GET", path, nil, 200)["data"].([]any)
	if len(keys) != 2 || len(keys[0].(object)) != 4 {
		t.Fatal("unexpected list shape")
	}
	d.json(secret, "GET", "/v1/parameters", nil, 200)
	del := path + "/" + key["id"].(string)
	d.json(write, "DELETE", path+"/bad", nil, 404)
	if out := d.json(admin, "DELETE", del, nil, 200); out["result"] != "success" {
		t.Fatal("delete failed")
	}
	d.json(admin, "DELETE", del, nil, 404)
	d.json(secret, "GET", "/v1/parameters", nil, 401)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	added := d.json(admin, "POST", path, nil, 201)
	d.json(admin, "DELETE", path+"/"+added["id"].(string), nil, 403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	d.json(admin, "GET", path, nil, 403)
	d.json(write, "GET", path, nil, 403)
}

func TestAgentAppKeys(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	pat := d.settingsToken()
	app, agent, snap := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'Agent','agent',false,false)`, app, d.Tenant)
	pgtest.Exec(t, db, `INSERT INTO agents(id,tenant_id,name,description,app_id,scope,source,role,active_config_snapshot_id)
        VALUES($1,$2,'Agent','',$3,'roster','agent_app','helper',$4)`, agent, d.Tenant, app, snap)
	console, open := "agent/"+agent+"/api-keys", openPrefix+"/apps/"+app+"/api-keys"
	endpoint := "agent/" + agent + "/api-"
	draft := d.JSON("GET", endpoint+"access", nil, 200)
	if draft["enabled"] != false || draft["access_ready"] != false || draft["api_key_count"] != float64(0) || draft["streaming_only"] != true || draft["chat_endpoint"] != d.URL+"/v1/chat-messages" {
		t.Fatal(draft)
	}
	d.JSON("POST", endpoint+"enable", object{"enable_api": true}, 409)
	d.JSON("POST", console, object{}, 409)
	d.json(pat, "POST", open, nil, 409)
	pgtest.Exec(t, db, `INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
        VALUES(gen_random_uuid(),$1,$2,$3,1,'save_current_version')`, d.Tenant, agent, snap)
	first := d.JSON("POST", console, object{}, 201)
	id := first["id"].(string)
	enabled := d.JSON("POST", endpoint+"enable", object{"enable_api": true}, 200)
	if enabled["enabled"] != true || enabled["access_ready"] != true || enabled["api_key_count"] != float64(1) || enabled["stop_endpoint"] != d.URL+"/v1/chat-messages/{task_id}/stop" {
		t.Fatal(enabled)
	}
	if keys := d.json(pat, "GET", open, nil, 200)["data"].([]any); len(keys) != 1 || keys[0].(object)["id"] != id {
		t.Fatal("OpenAPI key mismatch")
	}
	if keys := d.JSON("GET", "apps/"+app+"/api-keys", nil, 200)["data"].([]any); len(keys) != 1 || keys[0].(object)["id"] != id {
		t.Fatal("app key mismatch")
	}
	d.JSON("DELETE", console+"/"+id, nil, 204)
	second := d.json(pat, "POST", open, nil, 201)
	if keys := d.JSON("GET", console, nil, 200)["data"].([]any); len(keys) != 1 || keys[0].(object)["id"] != second["id"] {
		t.Fatal("agent key mismatch")
	}
	d.json(pat, "DELETE", open+"/"+second["id"].(string), nil, 200)
	if keys := d.JSON("GET", console, nil, 200)["data"].([]any); len(keys) != 0 {
		t.Fatal("deleted key still present")
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	if status := d.JSON("GET", endpoint+"access", nil, 200); status["api_key_count"] != float64(0) || status["enabled"] != true {
		t.Fatal(status)
	}
	d.JSON("POST", endpoint+"enable", object{"enable_api": false}, 403)
	d.JSON("GET", console, nil, 403)
	pgtest.Exec(t, db, "UPDATE agents SET status='archived' WHERE id=$1", agent)
	d.JSON("GET", endpoint+"access", nil, 404)
}
