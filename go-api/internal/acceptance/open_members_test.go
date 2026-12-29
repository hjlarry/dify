package acceptance_test

import (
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
}
