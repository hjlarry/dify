package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type pluginAccess struct {
	commercial.EnterprisePort
	scenes []string
}

func (p *pluginAccess) CheckAccess(_ context.Context, tenant, account, scene, kind, id string) (bool, error) {
	p.scenes = append(p.scenes, scene)
	return tenant == "workspace" && account == "account" && scene == "plugin_install" && kind == "" && id == "", nil
}

func TestPluginRBAC(t *testing.T) {
	access := &pluginAccess{}
	svc := usecase.Service{Auth: &accounts.Console{Enterprise: access}}
	svc.Auth.Config.RBACEnabled = true
	scope := domain.Scope{Tenant: "workspace", Account: "account"}
	ctx := identity.WithConsole(t.Context(), identity.ConsoleSubject{AccountID: scope.Account, Workspace: identity.Workspace{ID: scope.Tenant, Role: "normal"}})
	if _, err := svc.CheckPlugin(ctx, scope, ""); err != nil || len(access.scenes) != 0 {
		t.Fatal(access.scenes, err)
	}
	if _, err := svc.CheckPlugin(ctx, scope, "plugin_install"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CheckPlugin(ctx, scope, "plugin_delete"); !errors.Is(err, domain.ErrForbidden) {
		t.Fatal(err)
	}
	scope.Tenant = "other"
	if _, err := svc.CheckPlugin(ctx, scope, ""); !errors.Is(err, domain.ErrForbidden) || len(access.scenes) != 2 {
		t.Fatal(access.scenes, err)
	}
}
