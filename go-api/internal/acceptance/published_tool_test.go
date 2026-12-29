package acceptance_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const childGraph = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[{"variable":"left","label":"Left","type":"text-input","required":true},{"variable":"right","label":"Right","type":"text-input","required":true}]}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"choice","value_type":"string","value_selector":["s","left"]}]}}
],"edges":[{"source":"s","target":"end"}]}`

func TestPublishedWorkflowTool(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	read := d.openGrant("openapi:read", d.Tenant)
	child, _ := d.publish(childGraph)
	base := openPrefix + "/workspaces/" + d.Tenant + "/workflow-tools"
	const console = "workspaces/current/tool-provider/workflow/"
	body := object{"workflow_app_id": child, "name": "pick", "label": "Choose", "description": "Select one", "icon": object{"background": "#FFF", "content": "A"},
		"parameters": []object{{"name": "left", "description": "First", "form": "llm"}, {"name": "right", "description": "Second", "form": "llm"}}, "labels": []string{"search"}}
	d.json(read, "POST", base, body, 403)
	bad := maps.Clone(body)
	bad["name"] = "no spaces"
	d.json(token, "POST", base, bad, 422)
	bad["name"] = "valid"
	bad["parameters"] = []object{{"name": "missing", "description": "Missing", "form": "llm"}}
	d.json(token, "POST", base, bad, 400)
	res := d.json(token, "POST", base, body, 201)
	key := res["workflow_tool_id"].(string)
	if uuid.Validate(key) != nil || res["synced"] != true || len(res) != 11 || res["tool"].(object)["labels"].([]any)[0] != "search" || res["output_schema"].(object)["properties"].(object)["choice"].(object)["type"] != "string" {
		t.Fatal(res)
	}
	d.json(token, "POST", base, body, 400)
	url := base + "/" + key
	if row := d.json(read, "GET", url, nil, 200); row["workflow_app_id"] != child {
		t.Fatal(row)
	}
	if row := d.JSON("GET", console+"get?workflow_app_id="+child, nil, 200); row["workflow_tool_id"] != key {
		t.Fatal(row)
	}
	tools := d.Do("GET", "/console/api/"+console+"tools?workflow_tool_id="+key, "", nil, 200)
	var list []object
	if json.Unmarshal(tools, &list) != nil || len(list) != 1 || list[0]["name"] != "pick" {
		t.Fatal("bad tools")
	}
	_, appKey := d.publish(`{"nodes":[{"id":"s","data":{"type":"start"}},
 {"id":"w","data":{"type":"tool","provider_type":"workflow","provider_id":"` + key + `","tool_name":"pick","tool_parameters":{"left":"blue","right":"amber"}}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"value","value_selector":["w","choice"]}]}}],
 "edges":[{"source":"s","target":"w"},{"source":"w","target":"end"}]}`)
	run := func(expected string) {
		t.Helper()
		data := d.json(appKey, "POST", "/v1/workflows/run", object{"inputs": object{}, "response_mode": "blocking", "user": "caller"}, 200)["data"].(object)
		if data["status"] != "succeeded" || data["outputs"].(object)["value"] != expected {
			t.Fatal("wrong pinned output", data)
		}
	}
	run("blue")
	path := "apps/" + child + "/workflows/"
	hash := d.JSON("GET", path+"draft", nil, 200)["hash"]
	updated := strings.Replace(childGraph, `["s","left"]`, `["s","right"]`, 1)
	d.JSON("POST", path+"draft", object{"hash": hash, "graph": json.RawMessage(updated), "features": object{}}, 200)
	d.JSON("POST", path+"publish", object{}, 200)
	if d.json(read, "GET", url, nil, 200)["synced"] != false {
		t.Fatal("unexpected automatic sync")
	}
	run("blue")
	update := maps.Clone(body)
	delete(update, "workflow_app_id")
	update["privacy_policy"] = "example"
	delete(update, "labels")
	got := d.json(token, "PUT", url, update, 200)
	if got["synced"] != true || got["privacy_policy"] != "example" || len(got["tool"].(object)["labels"].([]any)) != 0 {
		t.Fatal(got)
	}
	run("amber")
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", d.Account)
	d.json(token, "DELETE", url, nil, 403)
	d.JSON("POST", console+"delete", object{"workflow_tool_id": key}, 403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='admin' WHERE account_id=$1", d.Account)
	d.json(token, "DELETE", url, nil, 200)
	if row := d.json(token, "GET", url, nil, 404); row["code"] != "provider_not_found" {
		t.Fatal(row)
	}
	d.json(token, "DELETE", url, nil, 404)
	d.JSON("POST", console+"create", body, 200)
	key = d.JSON("GET", console+"get?workflow_app_id="+child, nil, 200)["workflow_tool_id"].(string)
	update["workflow_tool_id"] = key
	update["name"] = "test"
	d.JSON("POST", console+"update", update, 200)
	if got := d.JSON("GET", console+"get?workflow_tool_id="+key, nil, 200); got["name"] != "test" {
		t.Fatal(got)
	}
	d.JSON("POST", console+"delete", object{"workflow_tool_id": key}, 200)
	pgtest.Exec(t, db, `UPDATE workflows w SET graph='{"nodes":[{"id":"p","data":{"type":"tool","credential_source":"end_user"}}]}' FROM apps a WHERE a.id=$1 AND w.id=a.workflow_id`, child)
	if got := d.json(token, "POST", base, body, 400); got["message"] != "Node p: EndUser credentials are not supported in workflow tools." {
		t.Fatal(got)
	}

}
