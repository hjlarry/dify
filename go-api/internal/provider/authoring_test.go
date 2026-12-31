package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func TestAuthoringTools(t *testing.T) {
	var offline atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/tools" {
			t.Error("unexpected dispatch", c.Path)
			http.NotFound(w, r)
			return
		}
		if offline.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		row := obj{"tenant_id": c.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": obj{
			"identity": obj{"name": "demo", "label": obj{"zh_Hans": "工具"}, "tags": []string{"search"}}, "credentials_schema": []obj{{"name": "password", "type": "secret-input", "default": "private"}},
			"tools": []obj{{"identity": obj{"name": "lookup", "label": obj{"en_US": "Search"}}, "description": obj{"llm": "Search for a topic", "human": obj{"en_US": "shown to caller"}}}},
		}}
		mock.Reply(w, []obj{row})
	})
	var svc *usecase.Service
	c := serveConfigured(t, d, func(s *usecase.Service) { svc = s })
	c.Login()
	db := c.Storage.PG
	id := uuid.NewString()
	const api = `INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer) VALUES($1,$2,$3,'Reports','private','openapi',$4,'{}','private','Daily','')`
	pgtest.Exec(t, db, api, id, c.Tenant, c.Account, `[false,{"method":"GET","server_url":"https://private.test","author":"team","summary":"Read","operation_id":"read","openapi":{"description":"Daily reports","headers":"private","responses":{"200":{"content":{"application/json":{"schema":{"type":"array"}}}}}}}]`)
	pgtest.Exec(t, db, strings.Replace(api, "'Reports'", "'Invalid'", 1), uuid.NewString(), c.Tenant, c.Account, "broken")
	pgtest.Exec(t, db, api, uuid.NewString(), uuid.NewString(), c.Account, `[{"method":"GET","server_url":"x","author":"x","operation_id":"private","openapi":{}}]`)
	pgtest.Exec(t, db, `INSERT INTO tool_mcp_providers(tenant_id,user_id,name,server_identifier,server_url,server_url_hash,encrypted_headers,authed,tools) VALUES($1,$2,'Docs','server','private','hash','private',true,$3)`, c.Tenant, c.Account, `[{"name":"skip"},{"name":"fetch","title":"Fetch","inputSchema":{"type":"object","properties":{"tag":{"type":"string"}},"required":["tag"]}}]`)
	for _, down := range []bool{false, true} {
		offline.Store(down)
		tools := svc.AuthoringTools(t.Context(), c.Tenant)
		encoded, err := json.Marshal(tools)
		if err != nil || strings.Contains(string(encoded), "private") {
			t.Fatal("private material reached catalogue")
		}
		var builtin, plugin, api, mcp bool
		last := ""
		for _, item := range tools {
			key := item.Provider + "\x00" + item.Name
			if key <= last {
				t.Fatal("unsorted or repeated tool", item.Name)
			}
			last = key
			switch item.Provider {
			case "time":
				builtin = true
			case mock.Provider:
				plugin = item.Label == "Search" && item.ProviderLabel == "工具" && item.NeedsCredentials && item.Description == "Search for a topic"
			case id:
				api = item.Name == "read" && item.Description == "Read — Daily reports" && item.NeedsCredentials && item.Responses.State == "declared" && item.Responses.Schemas[0].Schema["type"] == "array"
			case "server":
				mcp = strings.Contains(string(item.Input), `"required":["tag"]`) && item.Kind == "mcp" && item.CachedAuth && item.Name == "fetch" && len(item.Parameters) == 1 && item.Parameters[0]["required"] == true
			}
		}
		if !builtin || plugin == down || !api || !mcp {
			t.Fatal(down, builtin, plugin, api, mcp)
		}
	}
}
