package acceptance_test

import (
	"encoding/json"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenVersions(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	id := d.JSON("POST", "apps", object{"name": "Versions", "mode": "advanced-chat"}, 201)["id"].(string)
	base := "apps/" + id + "/workflows"
	path := openPrefix + "/apps/" + id + "/versions"
	d.JSON("POST", base+"/draft", object{"graph": json.RawMessage(graphLLM), "features": object{}}, 200)
	if got := d.json(token, "GET", path, nil, 200); len(got["data"].([]any)) != 0 || got["has_more"] != false {
		t.Fatal(got)
	}
	for _, name := range []string{"first", "", "live"} {
		d.JSON("POST", base+"/publish", object{"marked_name": name, "marked_comment": "saved " + name}, 200)
	}
	read := d.openGrant("openapi:read", d.Tenant)
	_, resource := d.personal(id)
	d.json(resource, "GET", path, nil, 403)
	d.json(token, "GET", path+"?page=-1&limit=101&named_only=notbool", nil, 422)
	all := d.json(read, "GET", path+"?extra=ignored", nil, 200)
	if _, ok := all["total"]; ok || len(all["data"].([]any)) != 3 || all["has_more"] != false || len(all["hints"].([]any)) != 0 {
		t.Fatal(all)
	}
	for i, raw := range all["data"].([]any) {
		row := raw.(object)
		if len(row) != 6 || row["current"] != (i == 0) || row["created_by"] != d.Account || row["created_at"].(float64) <= 0 || row["marked_comment"] != "saved "+row["marked_name"].(string) {
			t.Fatal(row)
		}
	}
	page := d.json(token, "GET", path+"?limit=1&named_only=1", nil, 200)
	if page["has_more"] != true || page["data"].([]any)[0].(object)["marked_name"] != "live" {
		t.Fatal(page)
	}
	hint := page["hints"].([]any)[0].(object)
	input := hint["input"].(object)
	if hint["op"] != "get.console_app.version" || input["app_id"] != id || input["page"] != float64(2) || input["named_only"] != true || input["limit"] != float64(1) {
		t.Fatal(hint)
	}
	page = d.json(token, "GET", path+"?named_only=true&page=2&limit=1", nil, 200)
	if page["has_more"] != false || page["data"].([]any)[0].(object)["marked_name"] != "first" {
		t.Fatal(page)
	}
	for _, n := range []string{"2147483649", "9223372036854775807"} {
		if got := d.json(token, "GET", path+"?page="+n+"&limit=2", nil, 200); len(got["data"].([]any)) != 0 {
			t.Fatal(got)
		}
	}
}

func TestOpenPublish(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	pat := d.settingsToken()
	app := d.JSON("POST", "apps", object{"name": "Publish", "mode": "workflow"}, 201)["id"].(string)
	path := openPrefix + "/apps/" + app
	publish := path + ":publish"
	var hash any
	save := func(graph string) {
		t.Helper()
		hash = d.JSON("POST", "apps/"+app+"/workflows/draft", object{"graph": json.RawMessage(graph), "features": object{}, "hash": hash}, 200)["hash"]
	}
	_, resource := d.personal(app)
	d.json(resource, "POST", publish, object{}, 403)
	d.json(d.openGrant("openapi:read", d.Tenant), "POST", publish, object{}, 403)
	d.json(pat, "POST", publish, object{"marked_name": nil, "marked_comment": false}, 422)
	d.json(pat, "POST", publish, object{"marked_name": "123456789012345678901"}, 422)
	d.json(pat, "POST", publish, object{"unexpected": true}, 422)
	if bad := d.json(pat, "POST", publish, object{}, 400); bad["code"] != "bad_request" || bad["message"] != "No valid workflow found." {
		t.Fatal(bad)
	}
	save(graphLLM)
	first := d.json(d.openGrant("openapi:write", d.Tenant), "POST", publish, object{}, 200)
	if _, ok := first["warning"]; !ok || first["warning"] != nil || first["version_id"] == "" {
		t.Fatal(first)
	}
	save(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"p","data":{"type":"code"}},{"id":"c","data":{"type":"end","outputs":[{"value_selector":["p","result"]}]}}],"edges":[{"source":"s","target":"c"}]}`)
	second := d.json(pat, "POST", publish, object{"marked_name": "v2", "marked_comment": "new"}, 200)
	if second["version_id"] == first["version_id"] || second["warning"] != `1 variable reference may read a skipped branch output. Use a Variable Aggregator or a default value — "c" ← "p".` {
		t.Fatal(second)
	}
	save(`{"nodes":[{"id":"hook","data":{"type":"trigger-webhook"}},{"id":"t","data":{"type":"tool","provider_type":"plugin","provider_id":"example","tool_name":"search","credential_source":"end_user","end_user_auth":{"purpose":"test","allowed_credential_types":["api-key"]}}}],"edges":[]}`)
	if bad := d.json(pat, "POST", publish, object{}, 400); bad["code"] != "end_user_auth_in_trigger_workflow" || bad["hint"] == nil {
		t.Fatal(bad)
	}
	rows := d.json(pat, "GET", path+"/versions", nil, 200)["data"].([]any)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	top := rows[0].(object)
	if top["id"] != second["version_id"] || top["created_at"] != second["created_at"] || top["current"] != true || top["marked_name"] != "v2" || top["marked_comment"] != "new" {
		t.Fatal(top)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", d.Account)
	d.json(pat, "POST", publish, object{}, 403)
}
