package usecase

import (
	"context"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
)

type archivePlan struct{ commercial.SaaSPort }

func (archivePlan) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	return commercial.TenantEntitlements{Plan: "team"}, nil
}

type archivePermission struct {
	commercial.EnterprisePort
	allowed bool
}

func (p archivePermission) CheckPermission(_ context.Context, tenant, actor, permission, id string) (bool, error) {
	return p.allowed && tenant == "workspace" && actor == "user" && permission == "workspace.role.manage" && id == "", nil
}
func TestArchiveRoleAdmission(t *testing.T) {
	s := Service{Auth: &accounts.Console{SaaS: archivePlan{}}}
	s.Auth.Config.Edition = "CLOUD"
	for _, tc := range []struct {
		role                        string
		rbac, managed, read, remove bool
	}{
		{"owner", false, false, true, true}, {"admin", false, false, true, false}, {"editor", false, false, false, false},
		{"owner", true, false, false, false}, {"admin", true, true, true, false}, {"editor", true, true, true, false}, {"owner", true, true, true, true},
	} {
		s.Auth.Config.RBACEnabled = tc.rbac
		s.Auth.Enterprise = archivePermission{allowed: tc.managed}
		ctx := identity.WithConsole(t.Context(), identity.ConsoleSubject{AccountID: "user", Workspace: identity.Workspace{ID: "workspace", Role: tc.role}})
		if (s.ArchiveAccess(ctx, false) == nil) != tc.read || (s.ArchiveAccess(ctx, true) == nil) != tc.remove {
			t.Errorf("access mismatch %+v", tc)
		}
	}
}
