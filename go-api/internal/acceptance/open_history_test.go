package acceptance_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenRunHistory(t *testing.T) {
	d := isolated(t, pgtest.Open(t), modelDaemon(t))
	d.start("api")
	d.Login()
	d.openModel()
	app, _ := d.publish(graphLLM)
	other, _ := d.publish(graphLLM)
	_, pat := d.personal(app)
	_, all := d.personal("")
	read := d.openGrant("openapi:read", d.Tenant)
	write := d.openGrant("openapi:write", d.Tenant)
	resource := d.appResourceKey(app)
	prefix := openPrefix + "/apps/" + app
	base := prefix + "/runs"
	d.json(resource, "GET", base, nil, 403)
	d.json(d.settingsToken(), "GET", base, nil, 403)
	d.json(pat, "GET", openPrefix+"/apps/"+other+"/runs", nil, 403)
	invalid := d.json(pat, "GET", base+"?last_id=bad&limit=101&status=paused&triggered_from=all", nil, 422)
	if len(invalid["details"].([]any)) != 4 {
		t.Fatal(invalid)
	}
	if res := d.json(pat, "GET", base+"?last_id="+uuid.NewString(), nil, 400); res["code"] != "bad_request" {
		t.Fatal(res)
	}
	published := d.stream(resource, "POST", prefix+"/workflow:run", object{})[0]["workflow_run_id"].(string)
	if first := d.json(read, "GET", base, nil, 200); len(first["data"].([]any)) != 0 || first["limit"] != float64(20) {
		t.Fatal(first)
	}
	id := d.stream(pat, "POST", prefix+"/draft/workflow:run", object{})[0]["workflow_run_id"].(string)
	next := d.stream(pat, "POST", prefix+"/draft/workflow:run", object{})[0]["workflow_run_id"].(string)
	page := d.json(read, "GET", base+"?status=succeeded&limit=1", nil, 200)
	if page["has_more"] != true || len(page["data"].([]any)) != 1 {
		t.Fatal(page)
	}
	cursor := page["data"].([]any)[0].(object)["id"].(string)
	hint := page["hints"].([]any)[0].(object)
	in := hint["input"].(object)
	if hint["op"] != "get.run" || in["app_id"] != app || in["last_id"] != cursor || in["status"] != "succeeded" || in["triggered_from"] != "debugging" {
		t.Fatal(hint)
	}
	second := d.json(pat, "GET", base+"?status=succeeded&limit=1&last_id="+cursor, nil, 200)
	if second["has_more"] != false || len(second["hints"].([]any)) != 0 || len(second["data"].([]any)) != 1 {
		t.Fatal(second)
	}
	last := second["data"].([]any)[0].(object)["id"]
	if (cursor != id || last != next) && (cursor != next || last != id) {
		t.Fatal("draft cursor skipped or repeated a run")
	}
	live := d.json(pat, "GET", base+"?triggered_from=app-run", nil, 200)
	if len(live["data"].([]any)) != 1 || live["data"].([]any)[0].(object)["id"] != published {
		t.Fatal(live)
	}
	for _, suffix := range []string{"", "/nodes"} {
		d.json(read, "GET", base+"/"+published+suffix, nil, 403)
		for _, path := range []string{base + "/bad", openPrefix + "/apps/" + other + "/runs/" + published} {
			if got := d.json(all, "GET", path+suffix, nil, 404); got["code"] != "run_not_found" {
				t.Fatal(got)
			}
		}
	}
	detail := d.json(write, "GET", base+"/"+published, nil, 200)
	if detail["id"] != published || detail["outputs"].(object)["answer"] != "hello world" || detail["created_by_end_user"] == nil || detail["graph"] == nil {
		t.Fatal(detail)
	}
	steps := d.json(pat, "GET", base+"/"+published+"/nodes", nil, 200)["data"].([]any)
	if len(steps) != 3 {
		t.Fatal("node count", len(steps))
	}
	for _, raw := range steps {
		step := raw.(object)
		if step["status"] != "succeeded" || step["node_id"] == "" || step["created_by_end_user"] == nil {
			t.Fatal(step)
		}
	}
}
