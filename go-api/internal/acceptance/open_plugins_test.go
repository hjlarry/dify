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

func TestOpenPluginTasks(t *testing.T) {
	const task = "d45e1e48-b7d7-4e1d-a25c-ce5a9fd5f4b1"
	var state atomic.Value
	state.Store("pending")
	var installs, lists atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		status := state.Load().(string)
		switch c.Path {
		case "management/fetch/manifest":
			if status == "uncached" {
				http.NotFound(w, r)
				return
			}
			if status == "daemon_error" {
				w.WriteHeader(503)
				return
			}
			if c.Query.Get("plugin_unique_identifier") != openPluginKey {
				t.Error(c.Query)
			}
			mock.Reply(w, object{"name": "demo"})
		case "management/decode/from_identifier":
			mock.Reply(w, object{"unique_identifier": openPluginKey, "manifest": object{"name": "demo"}})
		case "management/install/identifiers":
			installs.Add(1)
			if c.Method != "POST" || c.Body["source"] != "marketplace" || c.Body["plugin_unique_identifiers"].([]any)[0] != openPluginKey || c.Body["metas"].([]any)[0].(object)["plugin_unique_identifier"] != openPluginKey {
				t.Error(c.Body)
			}
			if status == "success" {
				mock.Reply(w, object{"task_id": "", "all_installed": true})
				return
			}
			mock.Reply(w, object{"task_id": task, "all_installed": false, "task": "hidden"})
		case "management/list":
			lists.Add(1)
			mock.Reply(w, object{"list": []object{pluginInstallation(c.Tenant)}, "total": 1})
		case "management/install/tasks/" + task:
			item := object{"plugin_id": openPluginID, "plugin_unique_identifier": openPluginKey, "status": status, "message": "result", "labels": object{"en_US": "hidden"}}
			result := object{"id": task, "tenant_id": c.Tenant, "status": status, "plugins": []object{item}}
			switch status {
			case "mismatched":
				result["status"] = "running"
				item["status"] = "running"
				result["id"] = "other"
			case "foreign":
				result["status"] = "failed"
				item["status"] = "failed"
				result["tenant_id"] = "foreign"
			}
			mock.Reply(w, result)
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	d := isolated(t, pgtest.Open(t), daemon)
	d.env = append(d.env, "MARKETPLACE_ENABLED=true", "MARKETPLACE_API_URL=http://127.0.0.1:1")
	d.start("api")
	d.Login()
	read, write := d.openGrant("openapi:read", d.Tenant), d.openGrant("openapi:write", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant
	install, check := base+"/plugins:install", base+"/plugin-tasks/"+task
	payload := object{"identifiers": []string{openPluginKey}}
	d.json(read, "POST", install, payload, 403)
	for _, bad := range []any{nil, []string{}, []any{true}, "bad"} {
		d.json(write, "POST", install, object{"identifiers": bad}, 422)
	}
	d.json(write, "POST", install, object{"identifiers": []string{openPluginKey}, "wrong": 1}, 422)
	d.json(write, "POST", install, object{"identifiers": []string{openPluginKey, "bad"}}, 400)
	change := func(setting string) {
		d.JSON("POST", "workspaces/current/plugin/permission/change", object{"install_permission": setting, "debug_permission": "admins"}, 200)
	}
	change("noone")
	if got := d.json(read, "GET", check, nil, 403); got["code"] != "plugin_install_forbidden" {
		t.Fatal(got)
	}
	if got := d.json(write, "POST", install, payload, 403); got["code"] != "plugin_install_forbidden" {
		t.Fatal(got)
	}
	change("admins")
	started := d.json(write, "POST", install, payload, 200)
	if len(started) != 3 || started["task_id"] != task || started["all_installed"] != false || started["hints"].([]any)[0].(object)["op"] != "describe.plugin.task" {
		t.Fatal(started)
	}
	for _, status := range []string{"pending", "running", "failed", "success"} {
		state.Store(status)
		got := d.json(read, "GET", check, nil, 200)
		row := got["plugins"].([]any)[0].(object)
		if got["status"] != status || got["task_id"] != task || len(row) != 4 || row["identifier"] != openPluginKey || row["message"] != "result" {
			t.Fatal(got)
		}
		hints := got["hints"].([]any)
		switch status {
		case "pending", "running":
			if len(hints) != 1 || hints[0].(object)["input"].(object)["task_id"] != task {
				t.Fatal(hints)
			}
		case "failed":
			if len(hints) != 0 {
				t.Fatal(hints)
			}
		case "success":
			if len(hints) != 2 || hints[0].(object)["op"] != "describe.model_provider" || hints[1].(object)["op"] != "describe.tool_provider" || hints[1].(object)["input"].(object)["provider"] != openPluginID+"/utils" {
				t.Fatal(hints)
			}
		}
	}
	done := d.json(write, "POST", install, payload, 200)
	if done["task_id"] != "" || done["all_installed"] != true || len(done["hints"].([]any)) != 2 {
		t.Fatal(done)
	}
	for _, status := range []string{"foreign", "mismatched", "unknown"} {
		state.Store(status)
		if got := d.json(read, "GET", check, nil, 503); got["code"] != "plugin_service_unavailable" {
			t.Fatal(got)
		}
	}
	for stateName, want := range map[string]string{"uncached": "marketplace_unavailable", "daemon_error": "plugin_service_unavailable"} {
		state.Store(stateName)
		if got := d.json(write, "POST", install, payload, 503); got["code"] != want {
			t.Fatal(got)
		}
	}
	if installs.Load() != 2 || lists.Load() != 2 {
		t.Fatal(installs.Load(), lists.Load())
	}
}

func TestOpenPluginRemoval(t *testing.T) {
	var removed, refuse, foreign atomic.Bool
	var uninstalls atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/list":
			rows := []object{}
			if !removed.Load() {
				tenant := c.Tenant
				if foreign.Load() {
					tenant = "other"
				}
				rows = append(rows, pluginInstallation(tenant))
			}
			mock.Reply(w, object{"list": rows, "total": len(rows)})
		case "management/uninstall":
			if c.Method != "POST" || len(c.Body) != 1 || c.Body["plugin_installation_id"] != openPluginInstallation {
				t.Error(c)
			}
			uninstalls.Add(1)
			if refuse.Load() {
				mock.Reply(w, false)
				return
			}
			removed.Store(true)
			mock.Reply(w, true)
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	db := pgtest.Open(t)
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	read, write := d.openGrant("openapi:read", d.Tenant), d.openGrant("openapi:write", d.Tenant)
	base := openPrefix + "/workspaces/" + d.Tenant + "/plugins/"
	url := base + openPluginID
	console := "workspaces/current/plugin/uninstall"
	pgtest.Exec(t, db, `INSERT INTO provider_credentials(tenant_id,provider_name,credential_name,encrypted_config)
        VALUES($1,'langgenius/demo/demo','first','opaque'),($1,'other/tool/tool','other','opaque')`, d.Tenant)
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(t.Context(), `SELECT count(*) FROM provider_credentials WHERE tenant_id=$1`, d.Tenant).Scan(&n); err != nil || n != want {
			t.Fatal(n, err)
		}
	}
	d.json(read, "DELETE", url, nil, 403)
	if got := d.json(write, "DELETE", base+"other/missing", nil, 404); got["code"] != "plugin_not_installed" || got["hint"] == nil {
		t.Fatal(got)
	}
	foreign.Store(true)
	d.json(write, "DELETE", url, nil, 503)
	foreign.Store(false)
	d.JSON("POST", console, object{"plugin_id": openPluginID}, 400)
	if uninstalls.Load() != 0 {
		t.Fatal("untrusted identifier reached uninstall")
	}
	body := object{"plugin_installation_id": openPluginInstallation, "plugin_id": "other/tool", "preserve_credentials": true}
	if got := d.JSON("POST", console, body, 200); got["success"] != true {
		t.Fatal(got)
	}
	count(2)
	// A stale Console retry cannot infer a credential prefix from its input.
	delete(body, "preserve_credentials")
	d.JSON("POST", console, body, 200)
	count(2)
	removed.Store(false)
	refuse.Store(true)
	if got := d.json(write, "DELETE", url, nil, 503); got["code"] != "plugin_service_unavailable" {
		t.Fatal(got)
	}
	count(2)
	refuse.Store(false)
	if got := d.json(write, "DELETE", url, nil, 200); got["deleted"] != true || got["plugin_id"] != openPluginID {
		t.Fatal(got)
	}
	count(1)
	var name string
	if err := db.QueryRow(t.Context(), `SELECT provider_name FROM provider_credentials WHERE tenant_id=$1`, d.Tenant).Scan(&name); err != nil || name != "other/tool/tool" {
		t.Fatal(name, err)
	}
	d.json(write, "DELETE", url, nil, 404)
	if uninstalls.Load() != 4 {
		t.Fatal(uninstalls.Load())
	}
}
