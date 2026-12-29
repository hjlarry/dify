package acceptance_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenWorkflowCreate(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	base := openPrefix + "/workspaces/" + d.Tenant + "/apps/"
	d.json(d.openGrant("openapi:read", d.Tenant), "POST", base+"workflow", nil, 403)
	for _, bad := range []object{{"name": ""}, {"name": "New", "mode": "workflow"}, {"name": "x", "icon_type": "other"}, {"name": "x", "description": strings.Repeat("名", 401)}} {
		if got := d.json(token, "POST", base+"workflow", bad, 422); got["code"] != "invalid_param" {
			t.Fatal(got)
		}
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	d.json(token, "POST", base+"workflow", object{"name": "Rejected"}, 403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	write := d.openGrant("openapi:write", d.Tenant)
	for _, mode := range []string{"workflow", "advanced-chat"} {
		got := d.json(write, "POST", base+mode, object{"name": "New " + mode, "icon_type": "link", "icon": "https://example.com/logo", "description": "测试"}, 201)
		if got["mode"] != mode || got["name"] != "New "+mode || len(got) != 3 {
			t.Fatal(got)
		}
		id := got["app_id"].(string)
		path := "apps/" + id + "/workflows/draft"
		draft := d.JSON("GET", path, nil, 200)
		graph := draft["graph"].(object)
		nodes, edges := graph["nodes"].([]any), graph["edges"].([]any)
		features := draft["features"].(object)
		if features["retriever_resource"].(object)["enabled"] != true {
			t.Fatal(features)
		}
		target := openPrefix + "/apps/" + id
		check := d.json(token, "GET", target+"/release:check", nil, 200)
		if check["ready"] != false || check["changes"].(object)["published"] != false {
			t.Fatal(check)
		}
		if mode == "workflow" {
			if len(nodes) != 0 || len(edges) != 0 {
				t.Fatal(graph)
			}
			graph["nodes"] = []any{object{"id": "s", "data": object{"type": "start"}}}
		} else {
			if len(nodes) != 3 || len(edges) != 2 || nodes[2].(object)["data"].(object)["answer"] != "{{#llm.text#}}" || nodes[1].(object)["position"].(object)["x"] != float64(380) {
				t.Fatal(graph)
			}
			issues := check["issues"].([]any)
			if len(issues) != 1 || issues[0].(object)["code"] != "resource_unavailable" || issues[0].(object)["node_id"] != "llm" {
				t.Fatal(issues)
			}
			nodes[0].(object)["data"].(object)["title"] = "Start here"
		}
		saved := d.JSON("POST", path, object{"graph": graph, "features": features, "hash": draft["hash"]}, 200)
		if saved["hash"] == nil || saved["hash"] == draft["hash"] {
			t.Fatal(saved)
		}
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM apps WHERE tenant_id=$1 AND icon_type='link'", d.Tenant).Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}
