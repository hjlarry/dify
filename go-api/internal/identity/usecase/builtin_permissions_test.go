package usecase

import (
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// spec: workspace-rbac/effective-and-batch-permissions-project-legacy-capabilities
func TestBuiltinPermissionScopes(t *testing.T) {
	c := Console{}
	for _, role := range []string{"owner", "admin", "editor", "dataset_operator", "normal", ""} {
		s := domain.ConsoleSubject{Workspace: domain.Workspace{Role: role}}
		p, err := c.Permissions(t.Context(), s, commercial.Resources{App: "a", Dataset: "d", Agent: "x"})
		if err != nil {
			t.Fatal(role, err)
		}
		member := role != ""
		if slices.Contains(p.Workspace.Keys, "skill.view") != member || !member && len(p.Workspace.Keys) != 0 {
			t.Fatal(role, p.Workspace)
		}
		for _, key := range []string{"contact.view", "contact.manage", "channel.manage"} {
			if slices.Contains(p.Workspace.Keys, key) != (role == "owner" || role == "admin") {
				t.Error(role, key)
			}
		}
		for kind, r := range map[string]commercial.ResourcePermissions{"app": p.App, "dataset": p.Dataset, "agent": p.Agent} {
			accessible := member && !(kind == "dataset" && role == "normal")
			for _, id := range []string{"first", "second"} {
				keys := r.For(id)
				if (len(keys) > 0) != accessible || !slices.Equal(keys, r.Default) {
					t.Fatal(role, kind, keys)
				}
				for _, key := range []string{"contact.view", "contact.manage", "channel.manage"} {
					if slices.Contains(keys, key) {
						t.Error(role, kind, key)
					}
				}
			}
		}
		if slices.Contains(p.Agent.Default, "agent.acl.edit") != (role == "owner" || role == "admin" || role == "editor") {
			t.Error(role, p.Agent)
		}
	}
}
