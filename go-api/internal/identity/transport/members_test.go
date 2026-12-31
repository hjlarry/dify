package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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
		_, _ = fmt.Fprintf(w, `{"%s":[{"id":"editor","name":"编辑"}]}`, id)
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

func TestPendingInvitations(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	identity := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := identity["tenant"].(string), identity["account"].(string)
	path := "/console/api/workspaces/" + tenant + "/members/pending-invitations"
	f.expect("GET", path, "", nil, 401)
	f.expect("GET", "/console/api/workspaces/"+uuid.NewString()+"/members/pending-invitations", "", jar, 403)
	get := func() []any { return payload(f.expect("GET", path, "", jar, 200))["invitations"].([]any) }
	if len(get()) != 0 {
		t.Fatal("expected empty list")
	}
	key := "isolated:member_invite:"
	expiry := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	add := func(token, role string, delay int, workspace string) string {
		email := token + "@example.org"
		id := uuid.NewString()
		pgtest.Exec(t, f.db, `INSERT INTO accounts(id,email,name,status) VALUES ($1,$2,'Guest','pending')`, id, email)
		if _, err := f.redis.ZAdd(key+"pending:"+tenant, float64(expiry.Unix()+int64(delay))+.125, token); err != nil {
			t.Fatal(err)
		}
		if err := f.redis.Set(key+"token:"+token, fmt.Sprintf(`{"account_id":%q,"workspace_id":%q,"email":%q,"role":%q}`, id, workspace, email, role)); err != nil {
			t.Error(err)
		}
		return id
	}
	add("earlier", "dataset_operator", -3, tenant)
	add("latest", "editor", 0, tenant)
	add("owner", "owner", 10, tenant)
	add("expired", "admin", -7200, tenant)
	add("other", "admin", 3, uuid.NewString())
	blocked := add("blocked", "normal", 5, tenant)
	if err := f.redis.Set(key+"subject:"+tenant+":"+blocked+":state", "revoked"); err != nil {
		t.Error(err)
	}
	add("used", "admin", 2, tenant)
	if err := f.redis.Set(key+"token:used:membership_used", "1"); err != nil {
		t.Error(err)
	}
	joined := add("joined", "admin", 6, tenant)
	pgtest.Exec(t, f.db, "INSERT INTO tenant_account_joins(tenant_id,account_id,role) VALUES($1,$2,'normal')", tenant, joined)
	changed := add("renamed", "normal", 7, tenant)
	pgtest.Exec(t, f.db, "UPDATE accounts SET email='changed@example.org' WHERE id=$1", changed)
	latest, _ := f.redis.Get(key + "token:latest")
	if err := f.redis.Set(key+"token:older", latest); err != nil {
		t.Error(err)
	}
	if _, err := f.redis.ZAdd(key+"pending:"+tenant, float64(expiry.Unix()-1), "older"); err != nil {
		t.Error(err)
	}
	rows := get()
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	v := rows[0].(map[string]any)
	if len(v) != 3 || v["email"] != "latest@example.org" || v["role"] != "editor" || v["expires_at"] != expiry.Add(125*time.Millisecond).Format(time.RFC3339Nano) || rows[1].(map[string]any)["role"] != "dataset_operator" {
		t.Fatal(rows)
	}
	revoke := path + "/revoke"
	f.auth.Config.InviteTTL = time.Hour
	f.expect("POST", "/console/api/workspaces/"+uuid.NewString()+"/members/pending-invitations/revoke", `{"email":"latest@example.org"}`, jar, 403)
	f.expect("POST", revoke, `{"email":"invalid"}`, jar, 422)
	f.expect("POST", revoke, `{"email":"renamed@example.org"}`, jar, 404)
	f.expect("POST", revoke, `{"email":"LATEST@example.org"}`, jar, 200)
	if f.redis.Exists(key+"token:latest") || f.redis.Exists(key+"token:older") || len(get()) != 1 {
		t.Fatal("duplicate invitation links survived revocation")
	}
	f.expect("POST", revoke, `{"email":"latest@example.org"}`, jar, 404)
	f.expect("POST", revoke, `{"email":"joined@example.org"}`, jar, 200)
	if _, err := f.auth.Accounts.MemberTarget(t.Context(), tenant, owner, joined); err == nil {
		t.Fatal("pending membership retained")
	}
	pgtest.Exec(t, f.db, "UPDATE tenant_account_joins SET role='editor' WHERE tenant_id=$1 AND account_id=$2", tenant, owner)
	f.expect("POST", revoke, `{"email":"earlier@example.org"}`, jar, 403)
	f.expect("GET", path, "", jar, 403)
}
