package acceptance_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestOpenDSLImport(t *testing.T) {
	db := pgtest.Open(t)
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/installation/fetch/batch" {
			t.Errorf("unexpected lookup %s", c.Path)
		}
		mock.Reply(w, []object{})
	})
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	token := d.settingsToken()
	path := openPrefix + "/workspaces/" + d.Tenant + "/apps/imports"
	read := d.openGrant("openapi:read", d.Tenant)
	d.json(read, "POST", path, nil, 403)
	for _, input := range []object{{}, {"mode": "ifpkg-url"}, {"mode": "yaml-url", "yaml_content": "{}"}, {"mode": "yaml-content", "yaml_content": "app: {}", "draft_hash": "old"}, {"mode": "yaml-content", "yaml_content": "{}", "new": 1}} {
		if got := d.json(token, "POST", path, input, 422); got["code"] != "invalid_param" {
			t.Fatal(got)
		}
	}
	if bad := d.json(token, "POST", path, object{"mode": "yaml-content", "yaml_content": "!!broken ["}, 400); bad["status"] != "failed" || bad["error"] == "" {
		t.Fatal(bad)
	}
	const source = `version: 0.7.0
kind: app
app: {mode: workflow, name: Original}
workflow:
  graph:
    nodes:
      - {id: s, data: {type: start, title: Start}}
      - {id: end, data: {type: end, title: Finish}}
    edges: [{source: s, target: end}]
  features: {}
`
	wrong := strings.Replace(source, "mode: workflow", "mode: advanced-chat", 1)
	bad := d.json(token, "POST", path, object{"mode": "yaml-content", "yaml_content": wrong}, 422)
	if bad["code"] != "dsl_invalid" || bad["details"].([]any)[0].(object)["type"] != "mode_incompatible" || bad["hints"].([]any)[0].(object)["op"] != "check.console_app.dsl" {
		t.Fatal(bad)
	}
	write := d.openGrant("openapi:write", d.Tenant)
	created := d.json(write, "POST", path, object{"mode": "yaml-content", "yaml_content": source, "name": "Renamed"}, 200)
	if created["status"] != "completed" || created["app_mode"] != "workflow" || len(created["hints"].([]any)) != 0 {
		t.Fatal(created)
	}
	app := created["app_id"].(string)
	if got := d.JSON("GET", "apps/"+app, nil, 200); got["name"] != "Renamed" {
		t.Fatal(got["name"])
	}
	api := openPrefix + "/apps/" + app
	exported := d.json(token, "GET", api+"/dsl", nil, 200)
	if !strings.Contains(exported["data"].(string), "variables: []") {
		t.Fatal("editor defaults missing")
	}
	newer := strings.Replace(source, "0.7.0", "1.0.0", 1)
	payload := object{"mode": "yaml-content", "yaml_content": newer, "app_id": app, "draft_hash": exported["draft_hash"]}
	confirm := func() string {
		t.Helper()
		got := d.json(token, "POST", path, payload, 202)
		hint := got["hints"].([]any)[0].(object)
		if got["status"] != "pending" || got["app_id"] != app || hint["op"] != "confirm.console_app.dsl_import" || hint["input"].(object)["import_id"] != got["id"] {
			t.Fatal(got)
		}
		return path + "/" + got["id"].(string) + ":confirm"
	}
	first := confirm()
	d.json(token, "PUT", api+"/env/v", object{"name": "A", "value_type": "string", "value": "first"}, 200)
	for _, call := range []struct {
		path string
		body object
	}{{first, nil}, {path, payload}} {
		if stale := d.json(token, "POST", call.path, call.body, 409); stale["code"] != "draft_changed" {
			t.Fatal(stale)
		}
	}
	exported = d.json(token, "GET", api+"/dsl", nil, 200)
	payload["draft_hash"] = exported["draft_hash"]
	next := confirm()
	d.json(read, "POST", next, nil, 403)
	done := d.json(write, "POST", next, nil, 200)
	if _, hasHints := done["hints"]; hasHints || done["status"] != "completed" || done["app_id"] != app {
		t.Fatal(done)
	}
	if got := d.json(token, "POST", next, nil, 400); got["status"] != "failed" {
		t.Fatal(got)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM apps WHERE tenant_id=$1", d.Tenant).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
