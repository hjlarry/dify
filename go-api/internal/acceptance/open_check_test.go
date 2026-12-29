package acceptance_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenDSLCheck(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	token := d.settingsToken()
	app := d.JSON("POST", "apps", object{"mode": "advanced-chat", "name": "Existing"}, 201)["id"].(string)
	path := openPrefix + "/workspaces/" + d.Tenant + "/apps/imports:check"
	_, resource := d.personal(app)
	d.json(resource, "POST", path, nil, 403)
	d.json(d.openGrant("openapi:read", d.Tenant), "POST", path, nil, 403)
	write := d.openGrant("openapi:write", d.Tenant)
	for _, bad := range []object{{}, {"yaml_content": 3}, {"yaml_content": "{}", "extra": 0}} {
		d.json(token, "POST", path, bad, 422)
	}
	for _, bad := range []string{"[]", "app: {mode: chat}", "app: {mode: workflow}\nworkflow: {environment_variables: [null]}", "app: {mode: workflow}\nworkflow: {environment_variables: [{name: test}]}"} {
		if got := d.json(token, "POST", path, object{"yaml_content": bad}, 400); got["code"] != "bad_request" {
			t.Fatal(got)
		}
	}
	graph := strings.Replace(graphLLM, `"type":"llm"`, `"type":"llm","context":{"enabled":false}`, 1)
	raw := "app: {mode: workflow}\nworkflow:\n  graph: " + strings.ReplaceAll(graph, "\n", " ")
	payload := object{"yaml_content": raw}
	got := d.json(write, "POST", path, payload, 200)
	issues := got["issues"].([]any)
	if got["valid"] != true || len(issues) != 1 || issues[0].(object)["severity"] != "warning" || issues[0].(object)["code"] != "resource_unavailable" || len(got["hints"].([]any)) != 0 {
		t.Fatal(got)
	}
	d.openModel()
	if got := d.json(token, "POST", path, payload, 200); got["valid"] != true || len(got["issues"].([]any)) != 0 {
		t.Fatal(got)
	}
	payload["app_id"] = uuid.NewString()
	d.json(token, "POST", path, payload, 404)
	payload["app_id"] = app
	got = d.json(token, "POST", path, payload, 200)
	issues = got["issues"].([]any)
	if got["valid"] != false || len(issues) != 1 || issues[0].(object)["code"] != "mode_incompatible" {
		t.Fatal(got)
	}
	var n int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM workflows WHERE tenant_id=$1", d.Tenant).Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
