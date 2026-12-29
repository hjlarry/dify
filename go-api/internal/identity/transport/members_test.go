package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestStudioMembers(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	ctx := t.Context()
	var tenant, account string
	if err := f.db.QueryRow(ctx, "SELECT tenant_id::text,account_id::text FROM tenant_account_joins").Scan(&tenant, &account); err != nil {
		t.Fatal(err)
	}
	id, other := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO accounts(id,name,email,status,avatar) VALUES
 ($1,'A_%','UPPER@example.com','pending','https://example.com/avatar'),
 ($2,'Secret','other@example.com','active',NULL)`, id, other)
	pgtest.Exec(t, f.db, `INSERT INTO tenant_account_joins(tenant_id,account_id,role)
 VALUES($1,$2,'normal'),(gen_random_uuid(),$3,'owner')`, tenant, id, other)
	const path = "/console/api/workspaces/current/members"
	get := func(q string) map[string]any { return payload(f.expect("GET", path+q, "", jar, 200)) }
	f.expect("GET", path, "", nil, 401)
	for _, q := range []string{"?page=0", "?page=2147483648", "?limit=101", "?limit=x"} {
		f.expect("GET", path+q, "", jar, 400)
	}
	if data := get(""); len(data) != 1 || len(data["accounts"].([]any)) != 2 {
		t.Fatal(data)
	}
	for _, q := range []string{"?keyword=_%25", "?keyword=upper%40", "?keyword=%20Upper%20"} {
		data := get(q)
		if data["total"] != float64(1) || data["pending_total"] != float64(1) {
			t.Fatal(data)
		}
		row := data["accounts"].([]any)[0].(map[string]any)
		if row["avatar_url"] != "https://example.com/avatar" || row["last_login_at"] != nil || row["roles"].([]any)[0].(map[string]any)["id"] != "normal" {
			t.Fatal(row)
		}
	}
	if doc := get("?limit=1&page=3"); doc["total"] != float64(2) || doc["pending_total"] != float64(1) || len(doc["accounts"].([]any)) != 0 {
		t.Fatal(doc)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs []string `json:"member_ids"`
		}
		if r.Method != "POST" || r.URL.RequestURI() != "/inner/api/rbac/members/rbac-roles/batch?language=zh" ||
			r.Header.Get("X-Inner-Tenant-Id") != tenant || r.Header.Get("X-Inner-Account-Id") != account ||
			r.Header.Get("Enterprise-Api-Secret-Key") != "key" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body.IDs) != 1 || body.IDs[0] != id {
			t.Error("bad RBAC request")
		}
		fmt.Fprintf(w, `{"%s":[{"id":"editor","name":"编辑"}]}`, id)
	}))
	defer server.Close()
	_, roles, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: server.URL, EnterpriseAPISecret: "key"})
	if err != nil {
		t.Fatal(err)
	}
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = roles
	row := get("?limit=1&keyword=upper&language=ZH")["accounts"].([]any)[0].(map[string]any)
	if row["role"] != "normal" || row["roles"].([]any)[0].(map[string]any)["name"] != "编辑" {
		t.Fatal(row)
	}
	server.Close()
	f.expect("GET", path+"?keyword=upper", "", jar, 503)
}
