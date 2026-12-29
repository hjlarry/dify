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
