package interop

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"os"
	"strings"
	"testing"
)

func localRBAC(t *testing.T) (commercial.EnterprisePort, string, string) {
	t.Helper()
	endpoint := os.Getenv("TEST_URL")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("run this test through run.sh using the temporary service")
	}
	_, e, err := httpclient.New(config.Config{Edition: "COMMUNITY", RBACEnabled: true, EnterpriseRBACAPIURL: endpoint, EnterpriseAPISecret: "offline-rbac"})
	if err != nil {
		t.Fatal(err)
	}
	return e, uuid.NewString(), uuid.NewString()
}

func TestLocalRBAC(t *testing.T) {
	e, tenant, actor := localRBAC(t)
	ctx := t.Context()

	for _, kind := range []string{"", "app", "dataset", "agent"} {
		cat, err := e.PermissionCatalog(ctx, tenant, actor, kind, "zh", true)
		if err != nil || len(cat.Groups) == 0 {
			t.Fatal("catalog", kind, err)
		}
		t.Log(kind, "groups", len(cat.Groups))
	}
	roles, err := e.WorkspaceRoles(ctx, tenant, actor, commercial.RoleQuery{Page: 1, Limit: 100})
	if err != nil || len(roles.Data) == 0 {
		t.Fatal("roles", err)
	}
	found := map[string]bool{}
	for _, r := range roles.Data {
		if r.System() {
			found[r.Tag] = true
		}
	}
	for _, tag := range []string{"owner", "admin", "editor", "normal", "no_access"} {
		if !found[tag] {
			t.Fatal(tag)
		}
	}
	save := commercial.RoleMutation{Name: "Testers", Keys: []string{"skill.view"}}
	role, err := e.SaveRole(ctx, tenant, actor, "", "zh", save)
	if err != nil {
		t.Fatal("create", err)
	}
	save.Name = "Support"
	if r, err := e.SaveRole(ctx, tenant, actor, role.ID, "zh", save); err != nil || r.Name != save.Name {
		t.Fatal("edit", r.Name, err)
	}
	if r, err := e.WorkspaceRole(ctx, tenant, actor, role.ID, "zh", true); err != nil || r.ID != role.ID {
		t.Fatal("role read", err)
	}
	member := uuid.NewString()
	if _, err = e.ReplaceRoles(ctx, tenant, actor, member, "en", []string{role.ID}); err != nil {
		t.Fatal("assign", err)
	}
	if binding, err := e.BoundRoles(ctx, tenant, actor, member, "zh"); err != nil || len(binding.Roles) != 1 {
		t.Fatal("bind read", err)
	}
	unbound := uuid.NewString()
	if batch, err := e.BatchBoundRoles(ctx, tenant, actor, []string{member, unbound}); err != nil || len(batch) != 2 || len(batch[member]) != 1 || batch[member][0].ID != role.ID || len(batch[unbound]) != 0 {
		t.Fatal("batch roles", batch, err)
	}
	if m, err := e.RoleMembers(ctx, tenant, role.ID, commercial.RoleQuery{}); err != nil || len(m.Data) != 1 {
		t.Fatal("member list", m.Data, err)
	}
	copy, err := e.CopyRole(ctx, tenant, actor, role.ID, "en", true)
	if err != nil {
		t.Fatal("copy", err)
	}
	if err = e.DeleteBindings(ctx, tenant, member); err != nil {
		t.Fatal("remove bindings", err)
	}
	if err = e.DeleteRole(ctx, tenant, actor, copy.ID, "en"); err != nil {
		t.Fatal("delete", err)
	}
}
