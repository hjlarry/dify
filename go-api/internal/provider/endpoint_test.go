package provider_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestPluginEndpoints(t *testing.T) {
	const root = ws + "endpoints"
	const secret = "plain-secret"
	uid := "org/hook:1.0.0@" + strings.Repeat("a", 64)
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "endpoint/list", "endpoint/list/plugin":
			if c.Query.Get("page") == "3" {
				mock.Reply(w, []obj{{"tenant_id": "other", "id": "foreign", "settings": obj{"key": secret}}})
				return
			}
			if c.Method != "GET" || c.Query.Get("page") != "2" || c.Query.Get("page_size") != "15" || c.Query.Has("user_id") || c.Path == "endpoint/list/plugin" && c.Query.Get("plugin_id") != "org/hook" {
				t.Error(c.Path, c.Query)
			}
			stamp := "2026-01-01T00:00:00Z"
			row := obj{"id": "e1", "created_at": stamp, "updated_at": stamp, "expired_at": stamp, "name": "hook", "user_id": "omitted", "enabled": true, "tenant_id": c.Tenant, "plugin_id": "org/hook", "hook_id": "abc", "settings": obj{"key": secret, "enabled": true, "nested": obj{"limit": 3}},
				"declaration": obj{"settings": []obj{{"name": "key", "type": "secret-input"}, {"name": "enabled", "type": "boolean"}}, "endpoints": []obj{{"path": "/example", "method": "HEAD"}}}}
			mock.Reply(w, []obj{row})
		case "endpoint/setup", "endpoint/update":
			if c.Method != "POST" || c.Body["name"] != "hook" || c.Body["user_id"] == nil || c.Body["settings"].(obj)["enabled"] != true {
				t.Error("unexpected endpoint change")
			}
			if c.Path == "endpoint/setup" && c.Body["plugin_unique_identifier"] != uid || c.Path == "endpoint/update" && c.Body["endpoint_id"] != "e1" {
				t.Error("wrong target")
			}
			mock.Reply(w, true)
		case "endpoint/enable", "endpoint/disable", "endpoint/remove":
			if c.Body["endpoint_id"] == "already-gone" {
				_ = json.NewEncoder(w).Encode(obj{"code": -500, "message": `{"error_type":"PluginDaemonInternalServerError","message":"failed to remove endpoint: record not found"}`})
				return
			}
			if c.Body["endpoint_id"] == "failed" {
				mock.Reply(w, false)
				return
			}
			if len(c.Body) != 1 || c.Body["endpoint_id"] != "e1" || c.Method != "POST" {
				t.Error(c.Path, c.Body)
			}
			mock.Reply(w, true)
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c := serve(t, d)
	c.Auth.Config.EndpointURLTemplate = "https://test.local/e/{hook_id}"
	c.Login()
	for _, route := range []string{"/list?page=2&page_size=15", "/list/plugin?page=2&page_size=15&plugin_id=org%2Fhook"} {
		result := c.JSON("GET", root+route, nil, 200)
		row := result["endpoints"].([]any)[0].(obj)
		values := row["settings"].(obj)
		if row["tenant_id"] != c.Tenant || row["user_id"] != nil || row["url"] != "https://test.local/e/abc" || row["created_at"] != "2026-01-01T00:00:00Z" || values["key"] != "pl********et" || values["nested"].(obj)["limit"] != float64(3) || row["declaration"].(obj)["endpoints"].([]any)[0].(obj)["hidden"] != false {
			t.Fatal("endpoint response changed")
		}
	}
	edit := obj{"plugin_unique_identifier": uid, "name": "hook", "settings": obj{"enabled": true}, "endpoint_id": "e1"}
	for _, path := range []string{"", "/create", "/update", "/delete", "/enable", "/disable"} {
		if result := c.JSON("POST", root+path, edit, 200); result["success"] != true {
			t.Fatal(path)
		}
	}
	edit["endpoint_id"] = "ignore-body"
	c.JSON("PATCH", root+"/e1", edit, 200)
	c.JSON("DELETE", root+"/e1", nil, 200)
	c.JSON("DELETE", root+"/already-gone", nil, 200)
	c.JSON("DELETE", root+"/failed", nil, 502)
	c.JSON("GET", root+"/list?page=3&page_size=15", nil, 400)
	n := len(d.Calls())
	c.JSON("GET", root+"/list?page_size=15", nil, 400)
	c.JSON("POST", root+"/create", obj{"plugin_unique_identifier": uid, "settings": obj{}}, 400)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	c.JSON("GET", root+"/list?page=1&page_size=1", nil, 403)
	c.JSON("PATCH", root+"/e1", edit, 403)
	if len(d.Calls()) != n {
		t.Fatal("unauthorized dispatch")
	}
}
