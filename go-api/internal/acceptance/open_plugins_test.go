package acceptance_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const openPluginID = "langgenius/demo"
const openPluginInstallation = "d83372bf-bd5b-47ab-bb1e-41fe5293271e"
const openPluginKey = "langgenius/demo:1.0.0@0123456789abcdef0123456789abcdef"

func pluginInstallation(tenant string) object {
	return object{"installation_id": openPluginInstallation, "plugin_id": openPluginID, "tenant_id": tenant, "plugin_unique_identifier": openPluginKey,
		"version": "1.0.0", "source": "marketplace", "meta": object{"secret": "hidden"}, "declaration": object{"label": object{"zh_Hans": "示例", "en_US": "Example"},
			"model": object{"provider": "demo"}, "tool": object{"identity": object{"name": "utils"}, "credentials_schema": object{"private": "hidden"}}}}
}

func TestOpenPlugins(t *testing.T) {
	var foreign atomic.Bool
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/list" || c.Query.Get("page_size") != "256" || c.Query.Get("page") != "1" {
			t.Error(c)
			http.NotFound(w, r)
			return
		}
		tenant := c.Tenant
		if foreign.Load() {
			tenant = "another-tenant"
		}
		strategy := object{"plugin_id": "vendor/agent", "plugin_unique_identifier": "vendor/agent:0.4.0@abcd", "version": "0.4.0", "source": "github",
			"declaration": object{"label": object{"en_US": "Agent"}, "agent_strategy": object{"name": "demo"}}}
		mock.Reply(w, object{"list": []object{pluginInstallation(tenant), strategy}, "total": 2})
	})
	d := isolated(t, pgtest.Open(t), daemon)
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant
	url := base + "/plugins"
	market := base + "/marketplace/plugins"
	d.json(read, "GET", market+"?category=bad&page=0&other=true", nil, 422)
	if got := d.json(read, "GET", market, nil, 503); got["code"] != "marketplace_disabled" || got["hint"] == nil {
		t.Fatal(got)
	}
	d.json(token, "GET", url+"?page=1", nil, 422)
	d.json(token, "GET", url+"?category=", nil, 422)
	all := d.json(read, "GET", url, nil, 200)
	rows := all["data"].([]any)
	if len(rows) != 2 || len(all["hints"].([]any)) != 0 {
		t.Fatal(all)
	}
	tool, agent := rows[0].(object), rows[1].(object)
	if agent["category"] != "agent-strategy" || agent["label"] != "Agent" || agent["provides"].(object)["tool_provider"] != nil {
		t.Fatal(agent)
	}
	if tool["category"] != "tool" || tool["label"] != "示例" || tool["latest_version"] != nil || tool["identifier"] != openPluginKey || len(tool) != 8 {
		t.Fatal(tool)
	}
	provides := tool["provides"].(object)
	if provides["tool_provider"] != "langgenius/demo/utils" || provides["model_provider"] != "langgenius/demo/demo" {
		t.Fatal(provides)
	}
	if err := d.cache.Set("plugin_service:latest_plugin:"+openPluginID, `{"plugin_id":"langgenius/demo","version":"2.0.0","unique_identifier":"langgenius/demo:2.0.0@abc","status":"active"}`); err != nil {
		t.Fatal(err)
	}
	b, _ := d.service(token, "GET", url+"?category=tool", nil, 200)
	if strings.Contains(string(b), "hidden") || strings.Contains(string(b), "Agent") || !strings.Contains(string(b), `"latest_version":"2.0.0"`) {
		t.Fatal(string(b))
	}
	foreign.Store(true)
	if got := d.json(token, "GET", url, nil, 503); got["code"] != "plugin_service_unavailable" {
		t.Fatal(got)
	}
}
