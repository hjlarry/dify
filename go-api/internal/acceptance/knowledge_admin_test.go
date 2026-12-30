package acceptance_test

import (
	"github.com/google/uuid"
	"reflect"
	"testing"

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
