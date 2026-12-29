package usecase

import (
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func TestPersonalSelectionUsesResourceVisibility(t *testing.T) {
	for _, kind := range []string{"app", "dataset"} {
		key := kind + ".acl.preview"
		workspace := []string{"dataset.create_and_management"}
		perms := commercial.ResourcePermissions{Overrides: []commercial.Override{
			{ResourceID: "read", PermissionSet: commercial.PermissionSet{Keys: []string{key}}},
			{ResourceID: "edit", PermissionSet: commercial.PermissionSet{Keys: []string{kind + ".edit"}}},
		}}
		anyMember := commercial.Whitelist{Unrestricted: true}
		scoped := visibility(kind, perms, workspace, anyMember)
		if scoped.All || scoped.IncludeOwn != (kind == "dataset") || !slices.Equal(scoped.IDs, []string{"read"}) {
			t.Fatal(scoped)
		}
		if !visibility(kind, perms, []string{key}, anyMember).All {
			t.Fatal("workspace preview dropped")
		}
		perms.Default = []string{kind + ".full_access"}
		if !visibility(kind, perms, nil, anyMember).All {
			t.Fatal("full access dropped")
		}
		restricted := visibility(kind, perms, workspace, commercial.Whitelist{IDs: []string{"specific"}})
		if restricted.All || restricted.IncludeOwn || !slices.Equal(restricted.IDs, []string{"specific"}) {
			t.Fatal(restricted)
		}
		if visibility(kind, perms, workspace, commercial.Whitelist{}).All {
			t.Fatal("empty whitelist admitted all")
		}
	}
}

func TestAgentVisibility(t *testing.T) {
	p := commercial.ResourcePermissions{Default: []string{"agent.acl.edit", "app.acl.preview"}, Overrides: []commercial.Override{
		{ResourceID: "a", PermissionSet: commercial.PermissionSet{Keys: []string{"agent.acl.preview"}}},
		{ResourceID: "b", PermissionSet: commercial.PermissionSet{Keys: []string{"agent.acl.monitor"}}},
	}}
	anyMember := commercial.Whitelist{Unrestricted: true}
	if v := visibility("agent", p, nil, anyMember); v.All || !slices.Equal(v.IDs, []string{"a"}) {
		t.Fatal(v)
	}
	if !visibility("agent", p, []string{"agent.acl.preview"}, anyMember).All {
		t.Fatal("missing default visibility")
	}
	if v := visibility("agent", p, []string{"agent.acl.preview"}, commercial.Whitelist{IDs: []string{"b"}}); v.All || !slices.Equal(v.IDs, []string{"b"}) {
		t.Fatal(v)
	}
}
