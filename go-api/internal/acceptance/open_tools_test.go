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
		case "management/tools":
			mock.Reply(w, []object{row("public"), row("oauth"), row("demo")})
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
