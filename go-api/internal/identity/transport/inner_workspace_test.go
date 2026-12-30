package transport_test

import (
	"context"
	"encoding/json"
	"errors"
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
