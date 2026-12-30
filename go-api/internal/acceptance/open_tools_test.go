package acceptance_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func toolCatalogDaemon(t *testing.T) *mock.Daemon {
	t.Helper()
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		row := func(name string) object {
			input := []object{
				{"name": "q", "label": object{"en_US": "Query"}, "type": "string", "form": "llm", "required": true, "llm_description": "Search term"},
				{"name": "limit", "label": object{"en_US": "Limit"}, "type": "number", "form": "form", "default": 3, "min": 1, "max": 10},
				{"name": "format", "type": "select", "form": "schema", "options": []object{{"value": "json"}}},
			}
			decl := object{"identity": object{"name": name, "label": object{"en_US": "Demo " + name}}, "tools": []object{
				{"identity": object{"name": "lookup", "label": object{"en_US": "Find"}}, "description": object{"human": object{"en_US": "Look up an item"}}, "parameters": input},
			}}
			schema := []object{{"name": "api_key", "type": "secret-input", "label": object{"en_US": "Key"}, "required": true}}
			switch name {
			case "demo":
				decl["credentials_schema"] = schema
			case "oauth":
				decl["oauth_schema"] = object{"credentials_schema": schema}
			}
			return object{"tenant_id": c.Tenant, "provider": name, "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl}
		}
		switch c.Path {
		case "management/tool":
			mock.Reply(w, row(c.Query.Get("provider")))
		case "management/models":
			mock.Reply(w, []object{})
		case "management/tools":
			mock.Reply(w, []object{row("public"), row("oauth"), row("demo")})
		case "dispatch/tool/invoke":
			pluginToolReply(t, w, c)
		case "dispatch/tool/validate_credentials":
			data := c.Body["data"].(object)
			mock.Send(w, object{"result": data["credentials"].(object)["api_key"] == "opaque-key"})
		default:
			t.Errorf("unexpected tool call: %s", c.Path)
			http.NotFound(w, r)
		}
	})
}

func TestOpenToolProvider(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, toolCatalogDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant + "/tool-providers/langgenius/demo/"
	url := base + "demo"
	credentials := url + "/credentials"
	public := d.json(read, "GET", base+"public", nil, 200)
	if public["configured"] != true || len(public["credential_types"].([]any)) != 0 || len(public["hints"].([]any)) != 1 {
		t.Fatal(public)
	}
	local := d.json(read, "GET", base+"time", nil, 200)
	if local["configured"] != true || len(local["credential_types"].([]any)) != 0 || len(local["credential_form"].([]any)) != 0 || len(local["credentials"].([]any)) != 0 || local["default_credential"] != nil || local["hints"].([]any)[0].(object)["op"] != "get.tool" {
		t.Fatal(local)
	}
	if got := d.json(token, "POST", base+"time/credentials", object{"credentials": object{"api_key": "x"}}, 400); got["code"] != "credential_oauth_only" {
		t.Fatal(got)
	}
	oauth := d.json(read, "GET", base+"oauth", nil, 200)
	if oauth["configured"] != false || oauth["credential_types"].([]any)[0] != "oauth2" || len(oauth["credential_form"].([]any)) != 0 {
		t.Fatal(oauth)
	}
	info := d.json(read, "GET", url, nil, 200)
	if info["configured"] != false || info["hints"].([]any)[0].(object)["op"] != "create.tool_provider.credential" || info["credential_form"].([]any)[0].(object)["name"] != "api_key" {
		t.Fatal(info)
	}
	payload := object{"credentials": object{"api_key": "opaque-key"}}
	if got := d.json(token, "POST", base+"oauth/credentials", payload, 400); got["code"] != "credential_oauth_only" {
		t.Fatal(got)
	}
	d.json(read, "POST", credentials, payload, 403)
	d.json(token, "POST", credentials, object{"credentials": object{"api_key": "invalid"}}, 400)
	d.json(token, "POST", credentials, object{"credentials": object{}, "name": strings.Repeat("X", 31)}, 422)
	first := d.json(token, "POST", credentials, payload, 201)
	if first["active"] != true || first["name"] != "API KEY 1" || len(first["hints"].([]any)) != 0 {
		t.Fatal(first)
	}
	id := first["id"].(string)
	patch := object{"name": "Renamed", "credentials": object{"api_key": "[__HIDDEN__]"}}
	if got := d.json(token, "PATCH", credentials+"/"+id, patch, 200); got["active"] != true || got["name"] != "Renamed" {
		t.Fatal(got)
	}
	if got := d.json(token, "POST", credentials, payload, 201); got["active"] != false {
		t.Fatal(got)
	}
	d.json(token, "DELETE", base+"public/credentials/"+id, nil, 404)
	hidden := uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tool_builtin_providers(id,tenant_id,provider,name,user_id,visibility,encrypted_credentials,is_default) VALUES($1,$2,$3,'private',gen_random_uuid(),'only_me','sealed',false)`, hidden, d.Tenant, mock.Provider)
	d.json(token, "PATCH", credentials+"/"+hidden, patch, 404)
	d.json(token, "DELETE", credentials+"/"+hidden, nil, 404)
	info = d.json(read, "GET", url, nil, 200)
	if info["configured"] != true || info["default_credential"].(object)["id"] != id || len(info["credentials"].([]any)) != 2 || len(info["credentials"].([]any)[0].(object)) != 2 {
		t.Fatal(info)
	}
	raw, _ := d.service(read, "GET", url, nil, 200)
	if strings.Contains(string(raw), "opaque-key") {
		t.Fatal("credentials exposed")
	}
	d.json(token, "DELETE", credentials+"/"+id, nil, 200)
	if got := d.json(token, "DELETE", credentials+"/"+id, nil, 404); got["code"] != "credential_not_found" {
		t.Fatal(got)
	}
}

func TestOpenToolList(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, toolCatalogDaemon(t))
	d.start("api")
	d.Login()
	read := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant
	list := func(query string) object {
		t.Helper()
		return d.json(read, "GET", base+"/tools"+query, nil, 200)
	}
	d.json(read, "GET", base+"/tools?provider_type=other", nil, 422)
	times := list("?provider_type=builtin&provider=time")
	if times["total"] != float64(5) || len(times["hints"].([]any)) != 0 {
		t.Fatal(times)
	}
	clock := times["data"].([]any)[0].(object)
	preset := clock["node_data"].(object)
	if clock["name"] != "current_time" || clock["configured"] != true || preset["provider_id"] != "time" || preset["plugin_id"] != nil || preset["plugin_unique_identifier"] != nil || preset["tool_configurations"].(object)["timezone"].(object)["value"] != "UTC" {
		t.Fatal(clock)
	}
	first := list("?provider_type=builtin&limit=1&page=4")
	if first["total"] != float64(12) || first["has_more"] != true || len(first["hints"].([]any)) != 1 || first["hints"].([]any)[0].(object)["input"].(object)["provider"] != mock.Provider {
		t.Fatal(first)
	}
	row := first["data"].([]any)[0].(object)
	node := row["node_data"].(object)
	if row["label"] != "Find" || row["configured"] != false || node["tool_node_version"] != "2" || node["provider_id"] != mock.Provider || node["plugin_unique_identifier"] != mock.Identifier {
		t.Fatal(row)
	}
	inputs, config := node["tool_parameters"].(object), node["tool_configurations"].(object)
	if len(inputs) != 1 || inputs["q"].(object)["type"] != "constant" || inputs["q"].(object)["value"] != nil || len(config) != 1 || config["limit"].(object)["value"] != float64(3) || row["parameters"].([]any)[2].(object)["options"].([]any)[0] != "json" {
		t.Fatal(row)
	}
	if last := list("?provider_type=builtin&limit=1&page=12"); last["has_more"] != false || len(last["hints"].([]any)) != 0 {
		t.Fatal(last)
	}
	d.json(d.settingsToken(), "POST", base+"/tool-providers/"+mock.Provider+"/credentials", object{"credentials": object{"api_key": "opaque-key"}}, 201)
	ready := list("?provider=" + mock.Provider + "&query=fiNd")
	if ready["total"] != float64(1) || ready["data"].([]any)[0].(object)["configured"] != true || len(ready["hints"].([]any)) != 0 {
		t.Fatal(ready)
	}

	// Discovery needs no API key, decrypted MCP endpoint, or online server.
	api, server, flow, app, version := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer)
 VALUES($1,$2,$3,'docs','{}','openapi','[{"operation_id":"latest","server_url":"https://private.example","parameters":[{"name":"q","type":"string","form":"llm"}]}]','{}','not-a-key','Documentation','')`, api, d.Tenant, d.Account)
	pgtest.Exec(t, db, `INSERT INTO tool_mcp_providers(id,tenant_id,user_id,name,server_identifier,server_url,server_url_hash,encrypted_headers,authed,tools,identity_mode)
 VALUES($1,$2,$3,'Docs MCP','docs','invalid-url','hash','invalid-headers',false,'[{"name":"ask","inputSchema":{"type":"object","properties":{"term":{"type":"string"}}}}]','idp_token')`, server, d.Tenant, d.Account)
	pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES($1,$2,$3,'Translator','workflow',true,true)`, app, d.Tenant, version)
	pgtest.Exec(t, db, `INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at)
 VALUES($1,$2,$3,$4,'workflow','published','{"nodes":[{"data":{"type":"start","variables":[{"type":"text-input","variable":"source","label":"Source"}]}},{"data":{"type":"end","outputs":[]}}]}','{}',now())`, version, d.Tenant, app, d.Account)
	pgtest.Exec(t, db, `INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,icon,label,description,version,parameter_configuration)
 VALUES($1,$2,$3,$4,'translate','{}','Translator','Translate','published','[{"name":"source","form":"llm","description":"Translate this"}]')`, flow, d.Tenant, d.Account, app)
	all := list("")
	if all["total"] != float64(15) {
		t.Fatal(all["total"])
	}
	for kind, ref := range map[string][]string{"mcp": {server, "docs", "ask"}, "workflow": {flow, flow, "translate"}, "api": {api, api, "latest"}} {
		page := list("?provider_type=" + kind)
		if page["total"] != float64(1) || len(page["hints"].([]any)) != 0 {
			t.Fatal(page)
		}
		row := page["data"].([]any)[0].(object)
		if row["provider"] != ref[0] || row["name"] != ref[2] || row["configured"] != (kind != "mcp") || row["node_data"].(object)["provider_id"] != ref[1] {
			t.Fatal(row)
		}
	}
	raw, _ := d.service(read, "GET", base+"/tools", nil, 200)
	for _, s := range []string{"opaque-key", "invalid-url", "private.example", "not-a-key", "invalid-headers"} {
		if strings.Contains(string(raw), s) {
			t.Fatal("tool catalogue exposed settings")
		}
	}
}
