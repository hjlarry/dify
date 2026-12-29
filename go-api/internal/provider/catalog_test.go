package provider_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestEditorCatalogs(t *testing.T) {
	var invalid atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		tenant := c.Tenant
		if invalid.Load() {
			tenant = "other"
		}
		decl := obj{"identity": obj{"name": "demo", "icon": "hash+1.svg", "label": obj{"en_US": "Demo"}}}
		row := obj{"tenant_id": tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl, "meta": obj{"version": "0.0.2", "runner": "private"}, "private": "private"}
		list := false
		switch c.Path {
		case "management/agent_strategies", "management/agent_strategy":
			list = c.Path == "management/agent_strategies"
			decl["strategies"] = []obj{{"identity": obj{"name": "react", "provider": "old"}, "parameters": []any{}}}
		case "management/triggers", "management/trigger":
			list = c.Path == "management/triggers"
			decl["subscription_constructor"] = obj{"credentials_schema": []obj{{"name": "key"}}, "oauth_schema": obj{"client_schema": []any{}}}
			decl["events"] = []obj{{"identity": obj{"name": "comment"}, "parameters": []any{}}}
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
			return
		}
		if list {
			if c.Query.Get("page") != "1" || c.Query.Get("page_size") != "256" {
				t.Error("paging")
			}
			mock.Reply(w, []obj{row})
		} else {
			if c.Query.Get("provider") != "demo" || c.Query.Get("plugin_id") != "langgenius/demo" {
				t.Error("identity")
			}
			mock.Reply(w, row)
		}
	})
	c := serve(t, d)
	c.Login()
	for _, tc := range []struct{ list, path string }{{"agent-providers", "agent-provider/" + mock.Provider}, {"triggers", "trigger-provider/" + mock.Provider + "/info"}} {
		body := c.Do("GET", "/console/api/"+ws+tc.list, "", nil, 200)
		var rows []obj
		if json.Unmarshal(body, &rows) != nil || len(rows) != 1 || strings.Contains(string(body), "private") {
			t.Fatal(string(body))
		}
		got := c.JSON("GET", ws+tc.path, nil, 200)
		if !reflect.DeepEqual(got, rows[0]) || got["plugin_unique_identifier"] != mock.Identifier {
			t.Fatal(got)
		}
		if tc.list == "triggers" {
			event := got["events"].([]any)[0].(obj)
			if got["name"] != mock.Provider || event["name"] != "comment" || event["identity"].(obj)["provider"] != mock.Provider || !reflect.DeepEqual(got["supported_creation_methods"], []any{"MANUAL", "OAUTH", "APIKEY"}) || !strings.Contains(got["icon"].(string), "?tenant_id="+c.Tenant+"&filename=hash%2B1.svg") {
				t.Fatal(got)
			}
			var icon string
			if json.Unmarshal(c.Do("GET", "/console/api/"+ws+"trigger-provider/"+mock.Provider+"/icon", "", nil, 200), &icon) != nil || icon != got["icon"] {
				t.Fatal(icon)
			}
		} else {
			decl := got["declaration"].(obj)
			if decl["identity"].(obj)["name"] != mock.Provider || decl["strategies"].([]any)[0].(obj)["identity"].(obj)["provider"] != mock.Provider || got["meta"].(obj)["version"] != "0.0.2" {
				t.Fatal(got)
			}
		}
		invalid.Store(true)
		c.Do("GET", "/console/api/"+ws+tc.list, "", nil, 502)
		c.JSON("GET", ws+tc.path, nil, 502)
		invalid.Store(false)
	}
	for _, call := range d.Calls() {
		if call.Tenant != c.Tenant {
			t.Fatal("tenant")
		}
	}
}
