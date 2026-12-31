package acceptance_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestKnowledgeSpaceAdministration(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	stop := d.start("api")
	d.Login()
	space, remote, member, tag := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	d.seedSpace(db, space, remote)
	d.cutoverSpaces(db)
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'Member','member@example.org','active')`, member)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')`, d.Tenant, member)
	pgtest.Exec(t, db, `INSERT INTO tags(id,tenant_id,name,type,created_by) VALUES($1,$2,'标签','knowledge',$3)`, tag, d.Tenant, d.Account)
	path := "knowledge-fs/spaces/" + space + "/"
	policy := path + "external-access"
	if doc := d.JSON("GET", policy, nil, 200); doc["personal_agent_enabled"] != true || doc["revision"] != float64(0) || len(doc) != 6 {
		t.Fatal(doc)
	}
	for _, bad := range []object{{}, {"members": nil}, {"members": []any{object{"account_id": member, "role": "admin"}}}, {"members": []any{object{"account_id": d.Account, "role": "viewer"}}}} {
		if got := d.JSON("PUT", path+"members", bad, 400); got["code"] != "knowledge_fs_invalid_request" {
			t.Fatal(got)
		}
	}
	binding := object{"account_id": member, "role": "viewer"}
	members := d.JSON("PUT", path+"members", object{"members": []any{binding}}, 200)
	if row := members["data"].([]any)[0].(object); row["status"] != "active" || row["account_id"] != member || row["revision"] != float64(0) {
		t.Fatal(row)
	}
	choice := object{"agent_enabled": false, "workflow_enabled": true, "service_api_enabled": false, "personal_agent_enabled": false}
	d.JSON("PUT", policy, object{"workflow_enabled": true}, 400)
	d.JSON("PUT", policy, choice, 200)
	delete(choice, "personal_agent_enabled")
	changed := d.JSON("PUT", policy, choice, 200)
	if changed["personal_agent_enabled"] != false || changed["revision"] != float64(1) {
		t.Fatal(changed)
	}
	tags := d.JSON("PUT", path+"tags", object{"tag_ids": []string{tag, tag}}, 200)
	if items := tags["data"].([]any); len(items) != 1 || items[0].(object)["type"] != "knowledge" {
		t.Fatal(items)
	}
	d.JSON("PUT", path+"tags", object{"tag_ids": []string{uuid.NewString()}}, 422)
	d.JSON("PUT", path+"tags", object{"unexpected": true}, 400)
	stop()
	d.start("api")
	for suffix, want := range map[string]object{"permissions": members, "external-access": changed, "tags": tags} {
		if got := d.JSON("GET", path+suffix, nil, 200); !reflect.DeepEqual(got, want) {
			t.Fatal(suffix, got, want)
		}
	}
	cli := openPrefix + "/workspaces/" + d.Tenant + "/knowledge-fs/knowledge-spaces/" + space + "/fs:ls"
	if got := d.json(d.settingsToken(), "GET", cli, nil, 403); got["code"] != "knowledge_base_agent_access_blocked" {
		t.Fatal(got)
	}
	if got := d.JSON("PUT", path+"tags", object{}, 200); len(got["data"].([]any)) != 0 {
		t.Fatal(got)
	}
	if got := d.JSON("PUT", path+"members", object{"members": []any{}}, 200); got["data"].([]any)[0].(object)["status"] != "revoked" {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=$1,visibility='all_team_members' WHERE id=$2`, member, space)
	d.JSON("GET", policy, nil, 403)
	root := "knowledge-fs/spaces/" + space
	d.JSON("DELETE", root, nil, 403)
	d.JSON("GET", path+"tags", nil, 200)
	d.JSON("PUT", path+"tags", object{}, 403)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET visibility='only_me' WHERE id=$1`, space)
	if got := d.JSON("GET", policy, nil, 404); got["code"] != "knowledge_fs_space_not_found" {
		t.Fatal(got)
	}
	d.JSON("DELETE", root, nil, 404)
	pgtest.Exec(t, db, `UPDATE knowledge_fs_control_spaces SET owner_account_id=$1 WHERE id=$2`, d.Account, space)
	d.JSON("DELETE", root, nil, 204)
	d.JSON("DELETE", root, nil, 204)
	if got := d.JSON("GET", root, nil, 200); got["state"] != "deleting" || got["technical_status"] != "not_ready" {
		t.Fatal(got)
	}
	if page := d.JSON("GET", "knowledge-fs/spaces", nil, 200); len(page["data"].([]any)) != 0 {
		t.Fatal(page)
	}
}

func TestKnowledgeSpaceAppBindings(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	stop := d.start("api")
	d.Login()
	control, second := uuid.NewString(), uuid.NewString()
	d.seedSpace(db, control, uuid.NewString())
	d.seedSpace(db, second, uuid.NewString())
	d.cutoverSpaces(db)
	root := "knowledge-fs/spaces/" + control + "/app-bindings"
	if got := d.JSON("GET", root, nil, 200); len(got["data"].([]any)) != 0 {
		t.Fatal(got)
	}
	add := func(mode, tenant string) string {
		app := uuid.NewString()
		pgtest.Exec(t, db, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Assistant',$3,true,true)`, app, tenant, mode)
		return app
	}
	agent := add("agent-chat", d.Tenant)
	flow := add("advanced-chat", d.Tenant)
	for _, v := range []object{
		{}, {"app_id": agent, "caller_kind": "other"}, {"app_id": agent, "caller_kind": "workflow"},
		{"app_id": flow, "caller_kind": "agent"}, {"app_id": add("chat", d.Tenant), "caller_kind": "agent"},
		{"app_id": add("agent", uuid.NewString()), "caller_kind": "agent"},
	} {
		d.JSON("PUT", root, v, 400)
	}
	remove := root + "/agent/" + agent
	d.JSON("DELETE", remove, nil, 400)
	d.JSON("DELETE", root+"/app/"+agent, nil, 400)
	input := object{"app_id": agent, "caller_kind": "agent"}
	b := d.JSON("PUT", root, input, 200)
	if b["id"] == "" || b["status"] != "active" || b["caller_kind"] != "agent" || b["app_id"] != agent || b["revision"] != 0.0 || len(b) != 5 {
		t.Fatal(b)
	}
	if got := d.JSON("PUT", root, input, 200); !reflect.DeepEqual(b, got) {
		t.Fatal(got)
	}
	other := d.JSON("PUT", root, object{"app_id": flow, "caller_kind": "workflow"}, 200)
	pgtest.Exec(t, db, `INSERT INTO knowledge_fs_capability_issuance_audits(tenant_id,control_space_id,trace_id,jti_hash,claims_summary)
 VALUES ($1,$2,gen_random_uuid()::text,gen_random_uuid()::text,json_build_object('subject',$3::text,'caller_kind','agent','grant_id',gen_random_uuid()::text))`, d.Tenant, control, "dify-app:"+agent)
	for range 2 {
		d.JSON("DELETE", remove, nil, 204)
	}
	stop()
	d.start("api")
	b["status"], b["revision"] = "revoked", 1.0
	list := d.JSON("GET", root, nil, 200)["data"].([]any)
	if len(list) != 2 {
		t.Fatal(list)
	}
	if agent > flow {
		list[0], list[1] = list[1], list[0]
	}
	if !reflect.DeepEqual(list, []any{b, other}) {
		t.Fatal(list)
	}
	b["status"], b["revision"] = "active", 2.0
	if got := d.JSON("PUT", root, input, 200); !reflect.DeepEqual(b, got) {
		t.Fatal(got)
	}
	var epoch, jobs int
	if err := db.QueryRow(t.Context(), `SELECT external_access_epoch,(SELECT count(*) FROM knowledge_fs_lifecycle_outbox
 WHERE tenant_id=$1 AND control_space_id=$2 AND command_payload->>'reason_code'='app_binding_revoked'
 AND command_payload->>'principal'=$3) FROM knowledge_fs_authorization_revisions WHERE tenant_id=$1 AND control_space_id=$2`, d.Tenant, control, "dify-app:"+agent).Scan(&epoch, &jobs); err != nil || epoch != 11 || jobs != 1 {
		t.Fatal(err, epoch, jobs)
	}
	if got := d.JSON("GET", "knowledge-fs/spaces/"+second+"/app-bindings", nil, 200); len(got["data"].([]any)) != 0 {
		t.Fatal(got)
	}
}

func TestKnowledgeSpaceAdminFailures(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.enableSpaces("http://127.0.0.1:1", spaceKey(t))
	d.start("api")
	d.Login()
	id := uuid.NewString()
	d.seedSpace(db, id, uuid.NewString())
	const root = "knowledge-fs/spaces/"
	path := root + id
	probes := []struct{ method, suffix string }{
		{"GET", "/permissions"}, {"GET", "/external-access"}, {"GET", "/app-bindings"}, {"DELETE", ""},
	}
	for _, p := range probes {
		d.JSON(p.method, path+p.suffix, nil, 503)
	}
	d.cutoverSpaces(db)
	for _, p := range append(probes, struct{ method, suffix string }{"GET", "/tags"}) {
		if row := d.JSON(p.method, root+"invalid"+p.suffix, nil, 404); row["code"] != "knowledge_fs_space_not_found" {
			t.Fatal(row)
		}
	}
	for _, address := range []string{path + "/tags", path + "/external-access", path + "/app-bindings", path + "/members"} {
		for _, mime := range []string{"text/plain", "application/json"} {
			d.Do("PUT", "/console/api/"+address, mime, strings.NewReader("{} {}"), 400)
		}
	}
	d.Do("PATCH", "/console/api/"+path, "application/json", strings.NewReader("{"), 400)
	d.Do("POST", "/console/api/knowledge-fs/spaces", "application/json", strings.NewReader("[]"), 400)
	for _, body := range []object{{"tag_ids": true}, {"tag_ids": []any{1}}, {"tag_ids": make([]string, 101)}, {"extra": nil}} {
		d.JSON("PUT", path+"/tags", body, 400)
	}
	for _, body := range []object{
		{"workflow_enabled": false, "agent_enabled": false, "service_api_enabled": false, "personal_agent_enabled": "invalid"},
		{"workflow_enabled": false, "agent_enabled": false, "service_api_enabled": false, "unknown": true},
	} {
		d.JSON("PUT", path+"/external-access", body, 400)
	}
	if p := d.JSON("GET", path+"/external-access", nil, 200); p["revision"] != 0.0 || p["personal_agent_enabled"] != true {
		t.Fatal("invalid policy applied", p)
	}
	if tags := d.JSON("GET", path+"/tags", nil, 200); len(tags["data"].([]any)) != 0 {
		t.Fatal(tags)
	}
}
