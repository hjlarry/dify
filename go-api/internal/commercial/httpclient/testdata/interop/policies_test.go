package interop

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestPolicies(t *testing.T) {
	e, tenant, actor := localRBAC(t)
	ctx := t.Context()
	if _, err := e.WorkspaceRoles(ctx, tenant, actor, commercial.RoleQuery{}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"app", "dataset", "agent"} {
		t.Run(kind, func(t *testing.T) {
			catalog, err := e.PermissionCatalog(ctx, tenant, actor, kind, "en", false)
			if err != nil || len(catalog.Groups) == 0 || len(catalog.Groups[0].Permissions) == 0 {
				t.Fatal("catalog", err)
			}
			input := commercial.PolicyMutation{Name: "Custom " + kind, Kind: kind, Permissions: []string{catalog.Groups[0].Permissions[0].Key}}
			policy, err := e.SavePolicy(ctx, tenant, actor, "", "en", input)
			if err != nil || policy.Kind != kind || policy.Name != input.Name || len(policy.Permissions) == 0 {
				t.Fatal("creation", err)
			}
			query := commercial.RoleQuery{Page: 1, Limit: 100, Language: "zh"}
			items, err := e.AccessPolicies(ctx, tenant, actor, kind, query)
			if err != nil || len(items.Data) == 0 || items.Pagination == nil {
				t.Fatal("listing", err)
			}
			input.Name += " v2"
			if _, err = e.SavePolicy(ctx, tenant, actor, policy.ID, "en", input); err != nil {
				t.Fatal("edit", err)
			}
			updated, err := e.AccessPolicy(ctx, tenant, actor, policy.ID, "en")
			if err != nil || updated.Name != input.Name || updated.Tenant != tenant {
				t.Fatal("read", err)
			}
			copied, err := e.CopyPolicy(ctx, tenant, actor, policy.ID, "en")
			if err != nil || copied.ID == policy.ID {
				t.Fatal("copy", err)
			}
			if err = e.DeletePolicy(ctx, tenant, actor, copied.ID, "en"); err != nil {
				t.Fatal("delete", err)
			}
		})
	}
}
