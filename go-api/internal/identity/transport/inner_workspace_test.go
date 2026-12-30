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
	f.redis.Set(queue, "unavailable")
	if out, err := c.ProvisionWorkspace(ctx, "", "created", nil); err != nil || out.ID == "" {
		t.Fatal(err)
	}
}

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
