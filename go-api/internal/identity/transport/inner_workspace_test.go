package transport_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type workspaceAuthority struct {
	commercial.CommunityPorts
	usage []float64
}

func (a *workspaceAuthority) SystemInfo(context.Context) (map[string]any, error) {
	if len(a.usage) == 0 {
		return nil, domain.ErrUnavailable
	}
	used := a.usage[0]
	a.usage = a.usage[1:]
	quota := map[string]any{"enabled": true, "limit": float64(2), "used": used}
	return map[string]any{"IsAllowCreateWorkspace": false, "License": map[string]any{"workspaces": quota}}, nil
}

func TestProvisionWorkspaceAdmission(t *testing.T) {
	f := fixture(t)
	f.setup()
	ctx := t.Context()
	const queue = "isolated:enterprise:workspace:sync:queue"
	c := f.auth
	c.Config.EnterpriseEnabled = true
	a := &workspaceAuthority{usage: []float64{2, 1, 2, 0, 0, 0, 0}}
	c.Enterprise = a
	id, email := uuid.NewString(), "alice@example.org"
	create := func(want error) {
		t.Helper()
		if _, err := c.ProvisionWorkspace(ctx, id, "tenant", &email); !errors.Is(err, want) {
			t.Fatalf("got %v want %v", err, want)
		}
	}
	create(domain.ErrWorkspaceLimit)
	create(domain.ErrWorkspaceLimit)
	if f.redis.Exists(queue) {
		t.Fatal("notification on quota failure")
	}
	create(nil)
	create(domain.ErrWorkspaceIDConflict)
	if len(a.usage) != 0 {
		t.Fatal("did not recheck workspace capacity")
	}
	c.Config.RBACEnabled = true
	other, err := c.ProvisionWorkspace(ctx, "", "ownerless", nil)
	if err != nil || other.ID == id || other.PublicKey == "" {
		t.Fatal("ownerless", err)
	}
	pending, err := f.redis.List(queue)
	if err != nil || len(pending) != 2 {
		t.Fatal("creation queue", err, len(pending))
	}
	for i, item := range pending {
		var data map[string]any
		if err := json.Unmarshal([]byte(item), &data); err != nil {
			t.Fatal(err)
		}
		if data["workspace_id"] != []string{other.ID, id}[i] || data["retry_count"] != float64(0) || data["source"] != "tenant_created" || uuid.Validate(data["task_id"].(string)) != nil {
			t.Fatal(data)
		}
		if _, err := time.Parse(time.RFC3339Nano, data["created_at"].(string)); err != nil {
			t.Fatal(err)
		}
	}
	// A failed notification must not turn an already committed workspace
	// into an apparent provisioning failure.
	// miniredis's direct Set rejects an existing list instead of replacing it.
	f.redis.Del(queue)
	if err := f.redis.Set(queue, "unavailable"); err != nil {
		t.Fatal(err)
	}
	if err := c.Sessions.QueueWorkspaceSync(ctx, id); err == nil || !strings.Contains(err.Error(), "WRONGTYPE") {
		t.Fatal("expected the queue to reject LPUSH", err)
	}
	out, err := c.ProvisionWorkspace(ctx, "", "created", nil)
	if err != nil || out.ID == "" {
		t.Fatal("workspace creation failed", err)
	}
	var committed bool
	if err := f.db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM tenants WHERE id=$1 AND name='created')", out.ID).Scan(&committed); err != nil || !committed {
		t.Fatal("workspace missing after notification failure", err)
	}
}

// spec: workspace-lifecycle/ee-owned-workspace-creation-uses-the-internal-caller-s-assigned-id
func TestInnerWorkspace(t *testing.T) {
	f := fixture(t)
	const path = "enterprise/workspace"
	call := func(route, input string, want int) map[string]any {
		t.Helper()
		return payload(f.adminRequest("POST", route, input, want))
	}
	call(path, "{}", 401)
	f.setup()
	call(path, "{}", 404)
	f.auth.Config.InnerAPI = true
	f.auth.Config.InnerAPIKey = "administrative"
	call(path, "{}", 422)
	if out := call(path, `{"name":"New","owner_email":"Alice@example.org"}`, 404); out["message"] != "owner account not found." {
		t.Fatal(out)
	}
	input := func(id string) string {
		return fmt.Sprintf(`{"name":"New","owner_email":"alice@example.org","workspace_id":%q}`, id)
	}
	for _, id := range []string{"bad", "00000000-0000-0000-0000-000000000000", "af5f0eb8-5bea-1a40-b7d9-073c321aad4d"} {
		call(path, input(id), 422)
	}
	id := uuid.NewString()
	data := call(path, input(strings.ToUpper(id)), 200)
	tenant := data["tenant"].(map[string]any)
	var owned bool
	if err := f.db.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM tenants t JOIN tenant_account_joins j ON t.id=j.tenant_id
        JOIN accounts a ON j.account_id=a.id WHERE t.id=$1 AND j.role='owner' AND lower(a.email)='alice@example.org')`, id).Scan(&owned); err != nil || !owned {
		t.Fatal("missing caller-assigned ownership", err)
	}
	if data["message"] != "enterprise workspace created." || len(tenant) != 6 || tenant["id"] != id || tenant["name"] != "New" || tenant["plan"] != "basic" || tenant["status"] != "normal" {
		t.Fatal("tenant response")
	}
	if _, err := time.Parse(time.RFC3339, tenant["created_at"].(string)); err != nil {
		t.Fatal(err)
	}
	if out := call(path, input(id), 409); out["message"] != "workspace ID already exists." {
		t.Fatal(out)
	}
	f.auth.Config.EnterpriseEnabled = true
	f.auth.Enterprise = &workspaceAuthority{usage: []float64{2}}
	if out := call(path, input(uuid.NewString()), 400); out["message"] != "" || out["code"] != "invalid_param" {
		t.Fatal(out)
	}
	tenant = call(path+"/ownerless", input(id), 200)["tenant"].(map[string]any)
	if len(tenant) != 8 || tenant["id"] == id || tenant["name"] != "New" || !strings.HasPrefix(tenant["encrypt_public_key"].(string), "-----BEGIN PUBLIC KEY-----") || len(tenant["custom_config"].(map[string]any)) != 0 {
		t.Fatal("ownerless response")
	}
}

func TestInnerWorkspaceMember(t *testing.T) {
	f := fixture(t)
	jar := f.setup()
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	tenant, owner := who["tenant"].(string), who["account"].(string)
	f.auth.Config.InnerAPI = true
	f.auth.Config.InnerAPIKey = "administrative"
	f.auth.Config.RBACEnabled = true
	f.auth.Config.BillingEnabled = true
	id, pending := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO accounts(id,name,email,status) VALUES($1,'New','new@example.org','active'),($2,'Pending','pending@example.org','pending')`, id, pending)
	body := map[string]any{"workspace_id": tenant, "account_id": id, "email": "new@example.org", "current": true}
	call := func(want int, msg string) map[string]any {
		t.Helper()
		data, _ := json.Marshal(body)
		r := payload(f.adminRequest("POST", "enterprise/workspace/member", string(data), want))
		if msg != "" && r["message"] != msg {
			t.Fatal(r)
		}
		return r
	}
	body["role"] = "owner"
	call(400, "cannot join workspace as owner.")
	body["role"] = "no"
	call(400, "invalid workspace member role.")
	delete(body, "role")
	body["workspace_id"] = uuid.NewString()
	call(404, "workspace not found.")
	body["workspace_id"] = tenant
	body["email"] = "New@example.org"
	call(404, "account not found.")
	body["email"] = "new@example.org"
	key := "isolated:tenant:" + tenant + ":billing_info"
	if err := f.redis.Set(key, "stale"); err != nil {
		t.Error(err)
	}
	result := call(200, "enterprise workspace member joined.")["member"].(map[string]any)
	if len(result) != 3 || result["workspace_id"] != tenant || result["account_id"] != id || result["role"] != "normal" || f.redis.Exists(key) {
		t.Fatal(result)
	}
	ctx := t.Context()
	j, ok, err := f.auth.Sessions.ClaimAccessSync(ctx)
	if err != nil || !ok || j.Actor != owner || j.Tenant != tenant || j.Member != id || j.Join == "" {
		t.Fatal("automatic access", err)
	}
	if err := f.auth.Sessions.SettleAccessSync(ctx, j, 0); err != nil {
		t.Fatal(err)
	}
	var current bool
	if err = f.db.QueryRow(ctx, "SELECT current FROM tenant_account_joins WHERE id=$1", j.Join).Scan(&current); err != nil || current {
		t.Fatal("changed current workspace", err)
	}
	if err := f.redis.Set(key, "stale"); err != nil {
		t.Error(err)
	}
	body["role"] = "admin"
	body["operator_account_id"] = owner
	call(200, "")
	if f.redis.Exists(key) {
		t.Fatal("billing cache survived role change")
	}
	body["account_id"], body["email"] = pending, "pending@example.org"
	call(200, "")
	if _, ok, err := f.auth.Sessions.ClaimAccessSync(ctx); err != nil || ok {
		t.Fatal("unwanted resource synchronization", err)
	}
}
