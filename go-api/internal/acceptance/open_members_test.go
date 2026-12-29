package acceptance_test

import (
	"strings"
	"testing"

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
}
