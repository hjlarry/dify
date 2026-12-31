package acceptance_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/crypto"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkflowToolPackageJourney(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	stop := d.start("api")
	d.Login()
	source := d.Tenant
	const console = "workspaces/current/tool-provider/workflow/"
	provider := func(app, name string, parameters []object) string {
		t.Helper()
		body := object{"workflow_app_id": app, "name": name, "label": "Choose", "description": "Choose a value", "icon": object{"background": "#FFF", "content": "A"}, "parameters": parameters, "labels": []string{"search"}}
		d.JSON("POST", console+"create", body, 200)
		return d.JSON("GET", console+"get?workflow_app_id="+app, nil, 200)["workflow_tool_id"].(string)
	}
	pick := func() string {
		t.Helper()
		app, _ := d.publish(childGraph)
		return provider(app, "pick", []object{{"name": "left", "description": "First", "form": "llm"}, {"name": "right", "description": "Second", "form": "llm"}})
	}
	caller := func(id, name, params string) string {
		t.Helper()
		app, _ := d.publish(fmt.Sprintf(`{"nodes":[{"id":"s","data":{"type":"start"}},
 {"id":"w","data":{"type":"tool","provider_type":"workflow","provider_id":%q,"tool_name":%q,"tool_parameters":%s}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"choice","value_type":"string","value_selector":["w","choice"]}]}}],
 "edges":[{"source":"s","target":"w"},{"source":"w","target":"end"}]}`, id, name, params))
		return app
	}
	leaf := pick()
	middle := caller(leaf, "pick", `{"left":"blue","right":"amber"}`)
	wrapper := provider(middle, "wrapper", []object{})
	root := caller(wrapper, "wrapper", "{}")
	export := func() []byte { return d.Do("GET", "/console/api/apps/"+root+"/export", "", nil, 200) }
	archive := export()
	pgtest.Exec(t, db, `UPDATE tool_workflow_providers SET parameter_configuration='[{"name":"gone","description":"not an input","form":"llm"}]' WHERE id=$1`, leaf)
	invalid := export()
	target := uuid.NewString()
	keys := crypto.CredentialKeys{Root: d.dir + "/storage"}
	public, err := keys.Create(t.Context(), target, false)
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "INSERT INTO tenants(id,name,encrypt_public_key) VALUES($1,'Destination',$2)", target, public)
	pgtest.Exec(t, db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'owner')", target, d.Account)
	d.JSON("POST", "workspaces/switch", object{"tenant_id": target}, 200)
	local := pick()
	check := func(apps, tools int) {
		t.Helper()
		var ok bool
		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM apps WHERE tenant_id=$1)=$2 AND
 (SELECT count(*) FROM tool_workflow_providers WHERE tenant_id=$1)=$3 AND
 (SELECT count(*) FROM tool_label_bindings WHERE tool_type='workflow')=$3+2 AND
 (SELECT count(*) FROM tool_workflow_providers WHERE tenant_id=$4)=2 AND
 EXISTS (SELECT 1 FROM tool_workflow_providers WHERE tenant_id=$1 AND id=$5 AND name='pick')`, target, apps, tools, source, local).Scan(&ok); err != nil || !ok {
			t.Fatal(apps, tools, err)
		}
	}
	upload := func(b []byte, status int) object {
		return d.consoleArchive("apps/imports", "workflow.ifpkg", b, status)
	}
	role := func(value string) {
		pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role=$1 WHERE tenant_id=$2 AND account_id=$3", value, target, d.Account)
	}
	check(1, 1)
	role("editor")
	upload(archive, 403)
	check(1, 1)
	role("admin")
	upload(invalid, 400)
	check(1, 1)
	imported := upload(archive, 200)
	if imported["status"] != "completed" {
		t.Fatal(imported)
	}
	check(4, 3)
	id := imported["app_id"].(string)
	path := "apps/" + id
	var newLeaf, newWrapper, child string
	if err := db.QueryRow(t.Context(), `SELECT a.id::text,b.id::text,b.app_id::text FROM tool_workflow_providers a,tool_workflow_providers b
 WHERE a.tenant_id=$1 AND b.tenant_id=$1 AND a.name='pick_2' AND b.name='wrapper'`, target).Scan(&newLeaf, &newWrapper, &child); err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ app, id, name string }{{id, newWrapper, "wrapper"}, {child, newLeaf, "pick_2"}} {
		data := d.JSON("GET", "apps/"+r.app+"/export?format=yaml", nil, 200)["data"].(string)
		if !strings.Contains(data, r.id) || !strings.Contains(data, r.name) || strings.Contains(data, leaf) || strings.Contains(data, wrapper) {
			t.Fatal(data)
		}
	}
	role("editor")
	exported := d.Do("GET", "/console/api/"+path+"/export", "", nil, 200)
	if got := upload(exported, 200); got["status"] != "completed" {
		t.Fatal(got)
	}
	check(5, 3)
	role("admin")
	d.JSON("POST", path+"/workflows/publish", object{}, 200)
	key := d.JSON("POST", path+"/api-keys", object{}, 201)["token"].(string)
	stop()
	d.start("api")
	data := d.json(key, "POST", "/v1/workflows/run", object{"inputs": object{}, "response_mode": "blocking", "user": "caller"}, 200)["data"].(object)
	if data["status"] != "succeeded" || data["outputs"].(object)["choice"] != "blue" {
		t.Fatal(data)
	}
}
