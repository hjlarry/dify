package interop

import (
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestWhitelists(t *testing.T) {
	e, tenant, actor := localRBAC(t)
	ctx := t.Context()
	member := uuid.NewString()
	roles, err := e.WorkspaceRoles(ctx, tenant, actor, commercial.RoleQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range roles.Data {
		switch role.Tag {
		case "normal":
			if _, err = e.ReplaceRoles(ctx, tenant, actor, member, "en", []string{role.ID}); err != nil {
				t.Fatal(err)
			}
		case "admin":
			if _, err = e.ReplaceRoles(ctx, tenant, actor, actor, "en", []string{role.ID}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, kind := range []string{"app", "dataset", "agent"} {
		t.Run(kind, func(t *testing.T) {
			target := commercial.AccessTarget{Tenant: tenant, Actor: actor, Kind: kind, Resource: uuid.NewString()}
			if err := e.SyncCreator(ctx, tenant, actor, kind, target.Resource); err != nil {
				t.Fatal("creator", err)
			}
			list, err := e.ResourceWhitelist(ctx, target, nil)
			if err != nil || !slices.Contains(list.Accounts, actor) {
				t.Fatal("creator list", list, err)
			}
			on := true
			if _, err = e.ResourceWhitelist(ctx, target, &on); err != nil {
				t.Fatal("toggle", err)
			}
			batch, err := e.WhitelistConfigs(ctx, tenant, actor, kind, []string{target.Resource})
			if err != nil || len(batch.Data) != 1 || !batch.Data[0].Automatic {
				t.Fatal("configs", batch, err)
			}
			entries := []commercial.WhitelistEntry{{Resource: target.Resource, Accounts: []string{member}, Policy: "default"}}
			for range 2 {
				if err = e.AppendWhitelist(ctx, tenant, actor, kind, entries); err != nil {
					t.Fatal("batch", err)
				}
			}
			if kind == "agent" {
				visible, err := e.AgentWhitelist(ctx, tenant, member)
				if err != nil || (!visible.Unrestricted && !slices.Contains(visible.IDs, target.Resource)) {
					t.Fatal("agent visibility after inclusion", visible, err)
				}
			}
			list, err = e.ResourceWhitelist(ctx, target, nil)
			if err != nil || !slices.Contains(list.Accounts, member) {
				t.Fatal("member list", list, err)
			}
			// The automatic inclusion toggle used by the 1.21.1 migration
			// preserves explicit members, even for a private dataset.
			off := false
			list, err = e.ResourceWhitelist(ctx, target, &off)
			if err != nil || list.Automatic || !slices.Contains(list.Accounts, member) {
				t.Fatal("retained explicit member", list, err)
			}
			if list.LegacyScope != "specific" {
				t.Fatal("legacy scope", list)
			}
			members := []string{uuid.NewString(), uuid.NewString()}
			if _, err = e.SaveUserPolicies(ctx, target, "", commercial.PolicyUserUpdate{Policies: []string{"default"}, Accounts: members}); err != nil {
				t.Fatal("batch replace", err)
			}
			list, err = e.ResourceWhitelist(ctx, target, nil)
			if err != nil || !slices.Contains(list.Accounts, members[0]) || !slices.Contains(list.Accounts, members[1]) {
				t.Fatal("batch lookup", list, err)
			}
			catalog, err := e.PermissionCatalog(ctx, tenant, actor, kind, "en", false)
			if err != nil {
				t.Fatal(err)
			}
			policy, err := e.SavePolicy(ctx, tenant, actor, "", "en", commercial.PolicyMutation{Name: "Test " + kind, Kind: kind, Permissions: []string{catalog.Groups[0].Permissions[0].Key}})
			if err != nil {
				t.Fatal(err)
			}
			assigned, err := e.SaveUserPolicies(ctx, target, member, commercial.PolicyUserUpdate{Policies: []string{policy.ID}})
			if err != nil || len(assigned.Policies) != 1 || assigned.Policies[0].ID != policy.ID {
				t.Fatal("assign", assigned, err)
			}
			users, err := e.PolicyUsers(ctx, target, commercial.RoleQuery{Page: 1, Limit: 20})
			if err != nil || len(users.Data) < 2 {
				t.Fatal("users", len(users.Data), err)
			}
			bindings, err := e.PolicyMembers(ctx, target, policy.ID)
			if err != nil || len(bindings.Data) != 1 || bindings.Data[0].Account != member {
				t.Fatal("direct", bindings, err)
			}
			if err = e.RemoveResourceMembers(ctx, target, policy.ID, []string{member}); err != nil {
				t.Fatal("delete", err)
			}
			if v, err := e.PolicyMembers(ctx, target, policy.ID); err != nil || len(v.Data) != 0 {
				t.Fatal("retained", v, err)
			}
		})
	}
}
