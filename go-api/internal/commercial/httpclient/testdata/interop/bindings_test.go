package interop

import (
	"github.com/google/uuid"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestBindings(t *testing.T) {
	e, tenant, actor := localRBAC(t)
	ctx := t.Context()
	q := commercial.RoleQuery{Language: "en"}
	if _, err := e.WorkspaceRoles(ctx, tenant, actor, q); err != nil {
		t.Fatal(err)
	}
	role, err := e.SaveRole(ctx, tenant, actor, "", "en", commercial.RoleMutation{Name: "Support", Keys: []string{"skill.view"}})
	if err != nil {
		t.Fatal(err)
	}
	member := uuid.NewString()
	if _, err = e.ReplaceRoles(ctx, tenant, actor, member, "en", []string{role.ID}); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"app", "dataset", "agent"} {
		t.Run(kind, func(t *testing.T) {
			w := commercial.AccessTarget{Tenant: tenant, Actor: actor, Kind: kind, Language: "zh"}
			r := w
			r.Resource = uuid.NewString()
			catalog, err := e.PermissionCatalog(ctx, tenant, actor, kind, "en", false)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := e.SavePolicy(ctx, tenant, actor, "", "en", commercial.PolicyMutation{Name: "Reviewer " + kind, Kind: kind, Permissions: []string{catalog.Groups[0].Permissions[0].Key}})
			if err != nil {
				t.Fatal(err)
			}
			assignments := commercial.BindingReplacement{Roles: []string{role.ID}, Accounts: []string{member}}
			res, err := e.ReplaceWorkspaceBindings(ctx, w, policy.ID, assignments)
			if err != nil || len(res.Roles) != 1 || len(res.Accounts) != 1 {
				t.Fatal("replace", res, err)
			}
			members, err := e.PolicyMembers(ctx, w, policy.ID)
			if err != nil || len(members.Data) != 1 || members.Data[0].Account != member {
				t.Fatal("workspace members", members, err)
			}
			roles, err := e.PolicyRoles(ctx, w, policy.ID)
			if err != nil || len(roles.Data) != 1 || roles.Data[0].Role != role.ID {
				t.Fatal("workspace roles", roles, err)
			}
			for _, locked := range []bool{true, false} {
				if _, err = e.SetBindingLock(ctx, tenant, actor, members.Data[0].ID, locked, "ja"); err != nil {
					t.Fatal("lock", err)
				}
			}
			for _, scope := range []commercial.AccessTarget{w, r} {
				matrix, err := e.AccessMatrix(ctx, scope, q)
				if err != nil || len(matrix.Items) == 0 {
					t.Fatal("matrix", scope.Resource, err)
				}
			}
			if _, err = e.ReplaceWorkspaceBindings(ctx, r, policy.ID, assignments); err == nil {
				t.Fatal("workspace write accepted a resource")
			}
			if _, err = e.PolicyMembers(ctx, r, policy.ID); err != nil {
				t.Fatal("members", err)
			}
			if _, err = e.PolicyRoles(ctx, r, policy.ID); err != nil {
				t.Fatal("roles", err)
			}
			if _, err = e.ReplaceWorkspaceBindings(ctx, w, policy.ID, commercial.BindingReplacement{}); err != nil {
				t.Fatal("clear", err)
			}
		})
	}
}
