package transport_test

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/transport"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

// spec: workspace-engine-selection/route-by-the-owner-of-a-request
func TestEngineRouteOwners(t *testing.T) {
	f, jar, actor := dualFixture(t)
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, f.db, sql, args...) }
	f.expect("PUT", enginePath, choiceBody(actor.ID, "go"), jar, 200)
	exec("INSERT INTO tenants(id,name) VALUES ($1,'classic')", other)
	exec("INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", other, actor.AccountID)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,app_model_config_id) VALUES
 ($1,$3,'chat','chat',true,true,$4),($2,$3,'workflow','workflow',true,true,null),(gen_random_uuid(),$5,'third','chat',true,true,null)`, appA, appB, actor.ID, appC, other)
	exec("INSERT INTO app_model_configs(id,app_id) VALUES($1,$2)", appC, appA)
	exec("INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES ($1,'Demo','hello','en-US','not_allow','')", appA)
	exec(`INSERT INTO api_tokens(app_id,tenant_id,token,type) VALUES ($1,NULL,'app-legacy','app'),($1,$2,'app-mismatch','app'),(NULL,$3,'dataset-key','dataset')`, appA, other, actor.ID)
	exec(`INSERT INTO api_tokens(app_id,tenant_id,token,type) SELECT id,tenant_id,'app-classic','app' FROM apps WHERE tenant_id=$1`, other)
	exec(`INSERT INTO resource_access_tokens(id,tenant_id,name,track_id,token,created_by) VALUES(gen_random_uuid(),$1,'key','1','sk-key',$2)`, actor.ID, actor.AccountID)
	exec(`INSERT INTO resource_access_tokens_relation(id,token_id,resource_type,app_id) SELECT gen_random_uuid(),id,'app',$1 FROM resource_access_tokens WHERE token='sk-key'`, appA)
	exec(`INSERT INTO app_mcp_servers(tenant_id,app_id,name,description,server_code,status,parameters) VALUES($1,$2,'MCP','','published','active','{}')`, actor.ID, appA)
	exec(`INSERT INTO workflow_webhook_triggers(tenant_id,app_id,node_id,webhook_id,created_by) VALUES($1,$2,'node','hook',$3)`, actor.ID, appB, actor.AccountID)
	exec(`INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,parameters,properties,credentials,credential_type,credential_expires_at,expires_at)
 VALUES(gen_random_uuid(),'callback',$1,$2,'provider','endpoint','{}','{}','{}','unauthorized',-1,-1)`, actor.ID, actor.AccountID)
	grant := uuid.NewString()
	exec(`INSERT INTO oauth_grants(id,tenant_id,account_id,resource,kind,name,scope) VALUES($1,$2,$3,$4,'personal','knowledge','knowledge:read')`, grant, actor.ID, actor.AccountID, domain.KnowledgeResource)
	exec(`INSERT INTO oauth_access_tokens(subject_email,account_id,client_id,device_label,prefix,token_hash,expires_at,grant_id)
 VALUES('owner@example.org',$1,'app','device','dfok_',$2,now()+interval '1 day',$3)`, actor.AccountID, domain.OAuthDigest("dfok_knowledge"), grant)
	run := seedApproval(t, f, actor.ID)
	exec(`INSERT INTO human_input_form_recipients(id,form_id,delivery_id,recipient_type,recipient_payload,access_token)
 SELECT gen_random_uuid(),id,gen_random_uuid(),'console','{}','form-token' FROM human_input_forms WHERE workflow_run_id=$1 LIMIT 1`, run)
	handler := transport.NewOpenAPI(transport.Console{Auth: f.auth}).Stamp(f.mux)
	route := func(path, token, code, app, expected string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/internal/engine-route", nil)
		req.Header.Set("X-Original-URI", path)
		req.Header.Set("X-Dify-Route-Key", "local-gateway")
		req.Header.Set("X-App-Code", code)
		req.Header.Set("X-Dify-App-ID", app)
		req.Header.Set("X-Dify-Engine", "go")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-App-Passport", token)
		}
		for name, v := range jar {
			req.AddCookie(&http.Cookie{Name: name, Value: v})
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 204 || w.Body.Len() != 0 || w.Header().Get("X-Dify-Engine") != expected || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: status=%d engine=%s want=%s", path, w.Code, w.Header().Get("X-Dify-Engine"), expected)
		}
	}
	route("/console/api/features", "", "", "", "go")
	route("/v1/workflows/run", "app-legacy", "", "", "go")
	route("/v1/chat-messages", "sk-key", "", appA, "go")
	route("/v1/chat-messages", "sk-key", "", appB, "python")
	route("/v1/chat-messages", "app-mismatch", "", "", "python")
	route("/v1/chat-messages", "app-classic", "hello", "", "python")
	route("/v1/chat-messages", "invalid", "", "", "python")
	route("/v1/datasets", "dataset-key", "", "", "go")
	route("/v1/knowledge-fs/spaces/list", "dataset-key", "", "", "go")
	route("/api/passport", "", "hello", "", "go")
	route("/api/passport/status?app_code=hello", "", "", "", "go")
	route("/api/webapp/access-mode?appId="+appA, "", "", "", "go")
	route("/api/form/human_input/form-token", "", "", "", "go")
	route("/api/site", "", "wrong", "", "python")
	classicApp, configID := uuid.NewString(), uuid.NewString()
	exec("INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api,app_model_config_id) VALUES($1,$2,'second','chat',true,true,$3)", classicApp, other, configID)
	exec("INSERT INTO app_model_configs(id,app_id) VALUES($1,$2)", configID, classicApp)
	exec("INSERT INTO sites(app_id,title,code,default_language,customize_token_strategy,custom_disclaimer) VALUES ($1,'Duplicate','hello','en-US','not_allow','')", classicApp)
	for app, want := range map[string]string{appA: "go", classicApp: "python"} {
		passport, err := crypto.IssueHS256JWT(map[string]any{"sub": "Web API Passport", "app_code": "hello", "app_id": app}, f.auth.Config.SecretKey)
		if err != nil {
			t.Fatal(err)
		}
		route("/api/site", passport, "hello", "", want)
	}
	route("/mcp/server/published/mcp", "", "", "", "go")
	route("/mcp/knowledge", "dfok_knowledge", "", "", "go")
	route("/openapi/v1/mcp/knowledge", "dfok_knowledge", "", "", "go")
	route("/triggers/webhook/hook", "", "", "", "go")
	route("/triggers/webhook-debug/hook", "", "", "", "go")
	route("/triggers/plugin/endpoint", "", "", "", "go")
	route("/triggers/plugin/missing", "", "", "", "python")
	route("/not-a-route", "app-legacy", "hello", "", "python")
	route("https://example.test/console/api/features", "", "", "", "python")
	var changed bool
	if err := f.db.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM api_tokens WHERE last_used_at IS NOT NULL)
 OR EXISTS (SELECT FROM oauth_access_tokens WHERE last_used_at IS NOT NULL) OR EXISTS (SELECT FROM end_users)`).Scan(&changed); err != nil || changed {
		t.Fatal(changed, err)
	}
	exec("UPDATE tenant_account_joins SET current=(tenant_id=$1) WHERE account_id=$2", other, actor.AccountID)
	route("/console/api/features", "", "", "", "python")
	route("/v1/workflows/run", "app-legacy", "", "", "go")
	if err := f.redis.Set(enginePrefix+"kill_switch", "python"); err != nil {
		t.Fatal(err)
	}
	route("/v1/workflows/run", "app-legacy", "", "", "python")
}

// spec: workspace-engine-selection/a-routing-decision-is-unavailable
func TestEngineRouteAdmission(t *testing.T) {
	f, jar, actor := dualFixture(t)
	h := transport.NewOpenAPI(transport.Console{Auth: f.auth}).Stamp(f.mux)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/missing", nil))
	if w.Code != 404 || w.Header().Get("X-Dify-Engine") != "go" {
		t.Fatal(w.Code, w.Header())
	}
	f.expect("GET", "/internal/engine-route", "", jar, 404)
	f.expect("PUT", enginePath, choiceBody(actor.ID, "go"), jar, 200)
	f.redis.SetError("ERR unavailable")
	req := httptest.NewRequest("GET", "/internal/engine-route", nil)
	req.Header.Set("X-Dify-Route-Key", "local-gateway")
	req.Header.Set("X-Original-URI", "/console/api/features")
	for k, v := range jar {
		req.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 204 || w.Header().Get("X-Dify-Engine") != "python" {
		t.Fatal(w.Code, w.Header())
	}
}

func TestEngineWorkspaceFeatures(t *testing.T) {
	f, jar, _ := dualFixture(t)
	d := payload(f.expect("GET", "/console/api/features", "", jar, 200))
	for _, k := range []string{"enable_installed_apps", "enable_api_based_extension", "enable_annotation_reply", "enable_snippets", "enable_app_audio_toggles", "enable_completion_create"} {
		if d[k] != false {
			t.Error(k, d[k])
		}
	}
	if v := d["app_tracing_providers"]; !reflect.DeepEqual(v, []any{"langfuse", "langsmith"}) {
		t.Errorf("unexpected tracing providers: %v", v)
	}
	if d["enable_external_agents"] != true {
		t.Error("external agent routes are supported", d["enable_external_agents"])
	}
	if d["enable_workflow_v2_studio"] != true {
		t.Error("dual studio", d["enable_workflow_v2_studio"])
	}
	single := fixture(t)
	legacy := single.setup()
	single.expect("GET", enginePath, "", legacy, 404)
	features := payload(single.expect("GET", "/console/api/features", "", legacy, 200))
	if features["enable_workflow_v2_studio"] != false || features["enable_external_agents"] != true {
		t.Fatal("standalone features", features["enable_workflow_v2_studio"], features["enable_external_agents"])
	}
}
