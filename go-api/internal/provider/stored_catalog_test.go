package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestStoredToolCatalog(t *testing.T) {
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		t.Error("stored tool discovery must not invoke a plugin", c.Path)
		http.NotFound(w, r)
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: time.Second})
	s, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	db := c.Storage.PG
	ctx := t.Context()
	const secret = "catalog-test-secret"
	const icon = `{"content":"🔎","background":"#131313"}`
	credentials, err := s.Vault.Encrypt(ctx, c.Tenant, domain.Credentials{"auth_type": "api_key_query", "api_key_value": secret, "api_key_query_param": "key", "removed": secret}, []string{"api_key_value"})
	if err != nil {
		t.Fatal(err)
	}
	const apiTools = `[{"server_url":"https://private.test","operation_id":"lookup","method":"GET","summary":"Search","author":"Team","parameters":[{"name":"q","type":"string","required":true}]}]`
	api, other := uuid.NewString(), uuid.NewString()
	const addAPI = `INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer) VALUES($1,$2,$3,'docs','{}','openapi',$4,$5,$6,'Documentation','')`
	pgtest.Exec(t, db, addAPI, api, c.Tenant, c.Account, apiTools, icon, credentials)
	pgtest.Exec(t, db, addAPI, uuid.NewString(), other, c.Account, "bad", icon, credentials)
	app, revision, flow := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES($1,$2,$3,'App','workflow',true,true)`, app, c.Tenant, uuid.NewString())
	const graph = `{"nodes":[{"data":{"type":"start","variables":[{"type":"select","variable":"lang","label":"Language","required":true,"options":["en","ja"]}]}},{"data":{"type":"code","outputs":{"private":{"type":"string"}}}},{"data":{"type":"end","outputs":[{"variable":"text"},{"variable":"answers","value_type":"Array[String]"}]}}]}`
	pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES($1,$2,$3,$4,'workflow','published',$5,'{}',now())`, revision, c.Tenant, app, c.Account, graph)
	pgtest.Exec(t, db, `INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,icon,label,description,version,parameter_configuration) VALUES($1,$2,$3,$4,'translate',$5,'Translator','Translate','published','[{"name":"lang","form":"llm","description":"Select language"}]')`, flow, c.Tenant, c.Account, app, icon)
	pgtest.Exec(t, db, `INSERT INTO tool_label_bindings(tool_type,tool_id,label_name) VALUES('workflow',$1,'translate'),('api',$2,'search'),('workflow',$2,'wrong-kind')`, flow, api)
	cipher, err := s.Vault.Encrypt(ctx, c.Tenant, domain.Credentials{"url": "https://mcp.test/" + secret + "?token=" + secret}, []string{"url"})
	if err != nil {
		t.Fatal(err)
	}
	stored, err := domain.ParseCredentials(cipher)
	if err != nil {
		t.Fatal(err)
	}
	const tools = `[{"name":"ask","title":"Question","inputSchema":{"type":"object","properties":{"count":{"type":["null","integer"]},"topic":{"anyOf":[{"type":"string"},{"type":"array"}]}},"required":["count"]},"outputSchema":{"type":"object"}}]`
	const addMCP = `INSERT INTO tool_mcp_providers(id,tenant_id,user_id,name,server_identifier,server_url,server_url_hash,encrypted_headers,authed,tools,identity_mode) VALUES($1,$2,$3,'Server','docs',$4,'hash','bad',true,$5,'idp_token')`
	mcp := uuid.NewString()
	pgtest.Exec(t, db, addMCP, mcp, c.Tenant, c.Account, stored["url"], tools)
	pgtest.Exec(t, db, addMCP, uuid.NewString(), other, c.Account, "bad", tools)
	sc := domain.Scope{Tenant: c.Tenant, Account: c.Account}
	for _, tc := range []struct{ kind, id, name, param string }{
		{"api", api, "lookup", "q"},
		{"workflow", flow, "translate", "lang"},
		{"mcp", mcp, "ask", "count"},
		{"mcp", "docs", "ask", "count"},
		{"builtin", "time", "current_time", "format"},
	} {
		declarations, err := s.AgentDeclarations(ctx, sc, tc.kind, tc.id)
		if err != nil || len(declarations.Actions) == 0 {
			t.Fatal(tc.kind, err)
		}
		tool := declarations.Actions[0]
		if tool.Name != tc.name || len(tool.Parameters) == 0 || tool.Parameters[0].Name != tc.param || !tool.Parameters[0].Required && tc.kind != "builtin" {
			t.Fatal(tc, tool)
		}
		if tc.kind == "mcp" && declarations.ID != "docs" {
			t.Fatal(declarations.ID)
		}
		data, err := json.Marshal(declarations)
		if err != nil || strings.Contains(string(data), secret) || strings.Contains(string(data), "private.test") {
			t.Fatal("unexpected agent declaration")
		}
	}
	if _, err := s.AgentDeclarations(ctx, domain.Scope{Tenant: other, Account: c.Account}, "api", api); err != domain.ErrMissing {
		t.Fatal(err)
	}
	fetch := func(kind string, want int) []obj {
		t.Helper()
		raw := c.Do("GET", "/console/api/"+ws+"tools/"+kind, "", nil, 200)
		var rows []obj
		if json.Unmarshal(raw, &rows) != nil || rows == nil || len(rows) != want || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "private.test") {
			t.Fatal("unexpected or sensitive catalog", kind)
		}
		return rows
	}
	const picker = "/console/api/" + ws + "tool-providers?type="
	for _, kind := range []string{"", "other"} {
		c.Do("GET", picker+kind, "", nil, 422)
	}
	if raw := c.Do("GET", picker+"model", "", nil, 200); strings.TrimSpace(string(raw)) != "[]" {
		t.Fatal(string(raw))
	}
	headers, err := s.Vault.Encrypt(ctx, c.Tenant, domain.Credentials{"X-API-Key": secret}, []string{"X-API-Key"})
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE tool_mcp_providers SET encrypted_headers=$1 WHERE id=$2", headers, mcp)
	for kind, id := range map[string]string{"api": api, "workflow": flow, "mcp": mcp} {
		raw := c.Do("GET", picker+kind, "", nil, 200)
		var list []obj
		if json.Unmarshal(raw, &list) != nil || len(list) != 1 || list[0]["id"] != id || list[0]["type"] != kind || strings.Contains(string(raw), secret) || strings.Contains(string(raw), "private.test") {
			t.Fatal("invalid provider", kind)
		}
		v := list[0]
		if kind == "mcp" {
			if v["masked_headers"].(obj)["X-API-Key"] != "ca***************et" || v["original_headers"] != nil || v["identity_mode"] != "idp_token" || v["server_url"] != "https://mcp.test/******" || len(v["tools"].([]any)) != 1 {
				t.Fatal("unexpected server settings")
			}
		} else if len(v["tools"].([]any)) != 0 || len(v["team_credentials"].(obj)) != 0 || v["workflow_app_id"] != nil {
			t.Fatal("unexpected provider detail", kind)
		}
	}
	a := fetch("api", 1)[0]
	if a["id"] != api || a["icon"].(obj)["content"] != "🔎" || a["team_credentials"].(obj)["api_key_value"] != "ca***************et" || len(a["labels"].([]any)) != 1 || a["tools"].([]any)[0].(obj)["name"] != "lookup" {
		t.Fatal(a)
	}
	f := fetch("workflow", 1)[0]
	tool := f["tools"].([]any)[0].(obj)
	param := tool["parameters"].([]any)[0].(obj)
	props := tool["output_schema"].(obj)["properties"].(obj)
	if f["workflow_app_id"] != app || f["name"] != "Translator" || tool["name"] != "translate" || param["type"] != "select" || len(param["options"].([]any)) != 2 || len(props) != 1 || props["answers"].(obj)["type"] != "array[string]" {
		t.Fatal(f)
	}
	pgtest.Exec(t, db, "UPDATE workflows SET tenant_id=$1 WHERE id=$2", other, revision)
	fetch("workflow", 0)
	if _, err := s.AgentDeclarations(ctx, sc, "workflow", flow); err != domain.ErrMissing {
		t.Fatal(err)
	}
	m := fetch("mcp", 1)[0]
	values := m["tools"].([]any)[0].(obj)["parameters"].([]any)
	if m["server_url"] != "https://mcp.test/******" || m["identity_mode"] != "idp_token" || m["configuration"].(obj)["timeout"] != float64(30) || values[0].(obj)["type"] != "number" || values[0].(obj)["required"] != true || values[1].(obj)["input_schema"] == nil || m["original_headers"] != nil {
		t.Fatal(m)
	}
	pgtest.Exec(t, db, `UPDATE tool_mcp_providers SET tools='[{"name":"old"},{"name":"new","inputSchema":{"type":"object"}}]' WHERE id=$1`, mcp)
	runtime, err := s.AgentDeclarations(ctx, domain.Scope{Tenant: c.Tenant}, "mcp", mcp)
	if err != nil || runtime.ID != "docs" || len(runtime.Actions) != 2 || runtime.Actions[0].Name != "old" || runtime.Actions[1].Name != "new" {
		t.Fatal(runtime, err)
	}
	editor, err := s.AgentDeclarations(ctx, sc, "mcp", mcp)
	if err != nil || len(editor.Actions) != 1 || editor.Actions[0].Name != "new" {
		t.Fatal(editor, err)
	}
}
