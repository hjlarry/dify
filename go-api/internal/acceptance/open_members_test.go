package acceptance_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestOpenMembers(t *testing.T) {
	db := pgtest.Open(t)
	d := isolated(t, db, modelDaemon(t))
	d.start("api")
	d.Login()
	id, other := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO accounts(id,name,email,status,avatar) VALUES
    ($1,'A','operator@example.test','active','https://example.org/face'),
    ($2,'B','other@example.test','active',NULL)`, id, other)
	pgtest.Exec(t, db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role)
        VALUES($1,$2,'dataset_operator'),(gen_random_uuid(),$3,'dataset_operator')`, d.Tenant, id, other)
	path := openPrefix + "/workspaces/" + d.Tenant + "/members"
	token := d.openGrant("openapi:read", d.Tenant)
	d.json(d.settingsToken(), "GET", path, nil, 403)
	d.json(token, "GET", path+"?keyword=A", nil, 422)
	rows := d.json(token, "GET", path+"?limit=1", nil, 200)
	if rows["total"] != float64(2) || rows["has_more"] != true || len(rows["hints"].([]any)) != 1 || len(rows["data"].([]any)) != 1 {
		t.Fatal(rows)
	}
	member := rows["data"].([]any)[0].(object)
	if len(member) != 6 || member["id"] != id || member["role"] != "dataset_operator" || member["avatar"] != "https://example.org/face" {
		t.Fatal(member)
	}
	operators := d.JSON("GET", "workspaces/current/dataset-operators", nil, 200)["accounts"].([]any)
	if len(operators) != 1 || operators[0].(object)["id"] != id || operators[0].(object)["avatar_url"] != "https://example.org/face" {
		t.Fatal(operators)
	}
	write := d.openGrant("openapi:write", d.Tenant)
	patch := func(token, account string, body object, status int) object {
		return d.json(token, "PATCH", path+"/"+account, body, status)
	}
	admin := object{"role": "admin"}
	patch(token, id, admin, 403)
	patch(write, id, object{"role": "owner"}, 422)
	patch(write, id, object{"role": nil}, 422)
	patch(write, id, object{"role": "normal", "unknown": true}, 422)
	patch(write, other, admin, 404)
	patch(write, strings.ToUpper(d.Account), admin, 400)
	if got := patch(write, id, admin, 200); got["result"] != "success" {
		t.Fatal(got)
	}
	patch(write, id, admin, 400)
	change := "workspaces/current/members/" + id + "/update-role"
	if got := d.JSON("PUT", change, admin, 400); got["code"] != "role_already_assigned" {
		t.Fatal(got)
	}
	d.JSON("PUT", change, object{"role": "dataset_operator"}, 400)
	d.JSON("PUT", change, object{"role": "editor"}, 200)
	if got := d.json(token, "GET", path+"?limit=1", nil, 200)["data"].([]any)[0].(object); got["role"] != "editor" {
		t.Fatal(got)
	}
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	patch(write, id, admin, 403)
	d.JSON("PUT", change, admin, 403)
	d.json(write, "DELETE", path+"/"+id, nil, 403)
	pgtest.Exec(t, db, "UPDATE tenant_account_joins SET role='owner' WHERE account_id=$1 AND tenant_id=$2", d.Account, d.Tenant)
	d.json(token, "DELETE", path+"/"+id, nil, 403)
	d.json(write, "DELETE", path+"/"+other, nil, 404)
	d.json(write, "DELETE", path+"/"+d.Account, nil, 400)
	link := "member_invite:token:remove"
	data, _ := json.Marshal(object{"account_id": id, "workspace_id": d.Tenant, "email": "operator@example.test", "role": "normal"})
	if err := d.cache.Set(link, string(data)); err != nil {
		t.Fatal(err)
	}
	d.cache.SetTTL(link, time.Hour)
	if _, err := d.cache.ZAdd("member_invite:pending:"+d.Tenant, float64(time.Now().Unix()+3600), "remove"); err != nil {
		t.Fatal(err)
	}
	consolePath := "workspaces/current/members/" + id
	d.JSON("DELETE", consolePath+"?keep_as_platform_contact=invalid", nil, 422)
	if got := d.json(write, "DELETE", path+"/"+id, nil, 200); got["result"] != "success" {
		t.Fatal(got)
	}
	state, err := d.cache.Get("member_invite:subject:" + d.Tenant + ":" + id + ":state")
	if err != nil || state != "revoked" || d.cache.Exists(link) {
		t.Fatal(state, err)
	}
	d.json(write, "DELETE", path+"/"+id, nil, 200)
	pgtest.Exec(t, db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')", d.Tenant, id)
	if got := d.JSON("DELETE", consolePath+"?keep_as_platform_contact=false", nil, 200); got["result"] != "success" || got["tenant_id"] != d.Tenant {
		t.Fatal(got)
	}
	if got := d.json(token, "GET", path, nil, 200); got["total"] != float64(1) {
		t.Fatal(got)
	}
}
