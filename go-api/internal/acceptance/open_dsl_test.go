package acceptance_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func dslDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/installation/fetch/batch" {
			t.Errorf("unexpected export lookup %s", c.Path)
		}
		mock.Reply(w, []object{})
	})
}

func TestOpenDSLExport(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, dslDaemon(t))
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	pat := d.settingsToken()
	path := openPrefix + "/apps/" + app
	export := path + "/dsl"
	_, resource := d.personal(app)
	d.json(resource, "GET", export, nil, 403)
	d.json(d.openGrant("openapi:read", d.Tenant), "GET", export, nil, 403)
	d.json(pat, "GET", export+"?workflow_id=bad&include_secret=bad", nil, 422)
	draftID := d.JSON("GET", "apps/"+app+"/workflows/draft", nil, 200)["id"].(string)
	if bad := d.json(pat, "GET", export+"?workflow_id="+draftID, nil, 404); bad["code"] != "version_not_found" {
		t.Fatal(bad)
	}
	const plainHash = "dc785bd9790ad20cb3975fcc77a0faa4ce1dd12e634b4b2d4e4c4a7d39f931c7"
	const secretHash = "05df19588f2d0488904ad491e8d577c8391540102bb80abbb84ede854af2188c"
	if got := d.json(pat, "GET", export, nil, 200); got["draft_hash"] != plainHash || !strings.Contains(got["data"].(string), "test-chat") {
		t.Fatal("invalid draft export")
	}
	add := func(value string) {
		t.Helper()
		d.json(pat, "PUT", path+"/env/x", object{"name": "KEY", "value_type": "secret", "value": value}, 200)
	}
	add("first-value")
	version := d.json(pat, "POST", path+":publish", nil, 200)["version_id"].(string)
	add("second-value")
	write := d.openGrant("openapi:write", d.Tenant)
	download := func(query, hash, value string) {
		t.Helper()
		raw, h := d.service(write, "GET", export+query, nil, 200)
		var got object
		if err := json.Unmarshal(raw, &got); err != nil || h.Get("Cache-Control") != "no-store" || got["draft_hash"] != hash {
			t.Fatal("invalid export response or stale hash")
		}
		yaml := got["data"].(string)
		if !strings.Contains(yaml, "KEY") || strings.Contains(yaml, "first-value") != (value == "first") || strings.Contains(yaml, "second-value") != (value == "second") {
			t.Fatal("incorrect DSL secret selection")
		}
	}
	download("", secretHash, "")
	download("?include_secret=yes", secretHash, "second")
	d.json(pat, "DELETE", path+"/env/x", nil, 200)
	download("?workflow_id="+version, plainHash, "")
	download("?workflow_id="+version+"&include_secret=true", plainHash, "first")
	pgtest.Exec(t, db, "DELETE FROM workflows WHERE app_id=$1 AND version='draft'", app)
	if bad := d.json(pat, "GET", export, nil, 404); bad["code"] != "draft_not_found" {
		t.Fatal(bad)
	}
	if got := d.json(pat, "GET", export+"?workflow_id="+version, nil, 200); got["draft_hash"] != nil {
		t.Fatal("missing draft must not yield a hash")
	}
}

func TestOpenDependencies(t *testing.T) {
	const market = "langgenius/first:1.2.3@abc"
	const pkg = "local/upload:4.5.6@xyz"
	db := pgtest.Open(t)
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if c.Path != "management/installation/missing" || len(c.Body["plugin_unique_identifiers"].([]any)) != 3 {
			t.Errorf("unexpected dependency lookup %s", c.Path)
		}
		mock.Reply(w, []object{{"plugin_unique_identifier": market, "current_identifier": "langgenius/first:0.1.0@old"}, {"plugin_unique_identifier": pkg}})
	})
	d := isolated(t, db, daemon)
	d.start("api")
	d.Login()
	app, _ := d.publish(graphLLM)
	key := "app_check_dependencies:" + app
	path := openPrefix + "/apps/" + app + "/dependencies:check"
	grant := d.openGrant("openapi:read", d.Tenant)
	got := d.json(grant, "GET", path, nil, 200)
	if len(got["hints"].([]any)) != 0 || len(got["leaked_dependencies"].([]any)) != 0 {
		t.Fatal(got)
	}
	raw, err := json.Marshal(object{"app_id": app, "dependencies": []object{
		{"type": "marketplace", "value": object{"marketplace_plugin_unique_identifier": market}},
		{"type": "package", "value": object{"plugin_unique_identifier": pkg}},
		{"type": "marketplace", "value": object{"marketplace_plugin_unique_identifier": "test/installed:1.0.0@known"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.cache.Set(key, string(raw)); err != nil {
		t.Fatal(err)
	}
	_, restricted := d.personal(app)
	d.json(restricted, "GET", path, nil, 403)
	got = d.json(grant, "GET", path, nil, 200)
	if len(got["leaked_dependencies"].([]any)) != 2 || len(got["hints"].([]any)) != 1 {
		t.Fatal(got)
	}
	hint := got["hints"].([]any)[0].(object)
	input := hint["input"].(object)
	ids := input["identifiers"].([]any)
	if hint["op"] != "install.plugin" || input["workspace_id"] != d.Tenant || len(ids) != 1 || ids[0] != market {
		t.Fatal(hint)
	}
	if len(daemon.Calls()) != 1 {
		t.Fatal("unauthorized or duplicate lookup")
	}
}
