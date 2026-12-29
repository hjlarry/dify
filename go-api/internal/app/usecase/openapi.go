package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
)

// A personal token's app scope and workspace administration scope are
// independent. A listing must still satisfy current memberships and RBAC.
func (s *Service) OpenApps(ctx context.Context, caller identity.OpenCaller, f domain.OpenAppsFilter) ([]domain.OpenApp, int, error) {
	if caller.External() {
		refs, total, err := s.Auth.Enterprise.ExternalApps(ctx, f.Page, f.Limit, f.Mode, f.Search)
		if err != nil {
			return nil, 0, identity.Reject(503, "unknown", "Internal Server Error")
		}
		rows, err := s.Apps.ExternalApps(ctx, refs)
		return rows, total, err
	}
	f.Account = caller.Account
	f.Workspaces = nil
	f.Bound = nil
	f.AllApps = true
	pinned := caller.Workspace != nil || caller.Resource != nil
	if k := caller.Resource; k != nil {
		f.AllApps = false
		f.Bound = k.Apps
		f.Workspaces = []domain.OpenWorkspace{{Tenant: k.Workspace.ID, All: true}}
	} else {
		if caller.Account == "" {
			return nil, 0, domain.ErrForbidden
		}
		if g := caller.Personal; g != nil {
			f.AllApps = g.ResourceMode == "all"
			if g.ResourceMode == "selected" {
				for _, ref := range g.Resources {
					if ref.Kind == "app" {
						f.Bound = append(f.Bound, ref.ID)
					}
				}
			}
			if !f.AllApps && len(f.Bound) == 0 {
				return []domain.OpenApp{}, 0, nil
			}
		}
		var spaces []identity.Workspace
		if caller.Workspace != nil {
			spaces = []identity.Workspace{*caller.Workspace}
		} else {
			var err error
			spaces, err = s.Auth.OpenWorkspaces(ctx, caller)
			if err != nil {
				return nil, 0, err
			}
		}
		for _, w := range spaces {
			if w.Status == "archive" || w.Role == "" {
				continue
			}
			v := identity.Visibility{All: true}
			if s.Auth.Config.RBACEnabled {
				sub := identity.ConsoleSubject{AccountID: caller.Account, Workspace: w}
				p, err := s.Auth.Permissions(ctx, sub, commercial.Resources{})
				if err != nil {
					return nil, 0, err
				}
				v, err = s.Auth.VisibleApps(ctx, sub, p)
				if err != nil {
					return nil, 0, err
				}
			}
			f.Workspaces = append(f.Workspaces, domain.OpenWorkspace{Tenant: w.ID, All: v.All, Allowed: v.IDs})
		}
	}
	if f.ExactID != "" && pinned {
		f.Page, f.Limit = 1, 1
	}
	return s.Apps.OpenApps(ctx, f)
}

// OpenSettingScope checks the explicit operation's console permission.
// Web access to a published app never grants administrative access.
func (s *Service) OpenSettingScope(ctx context.Context, c identity.OpenCaller, kind string, write bool) (domain.Scope, error) {
	var sc domain.Scope
	if c.Account == "" || c.App == nil || c.Workspace == nil || c.App.TenantID != c.Workspace.ID {
		return sc, domain.ErrForbidden
	}
	scene, agent, member := "app_view_layout", "agent_preview", true
	switch kind {
	case "delete":
		scene, agent, member = "app_delete", "agent_delete", false
	case "dsl":
		scene, agent, member = "app_import_export_dsl", "", false
	case "versions":
		member = false
	case "environment":
		scene, agent, member = "app_edit", "", false
	case "release":
		scene, agent, member = "app_release_and_version", "", false
	case "runs":
		scene, agent, member = "app_create_and_management", "", true
	case "test":
		scene, agent, member = "app_test_and_run", "agent_test_and_run", false
	case "app_info":
		if write {
			scene, agent, member = "app_edit", "agent_edit", false
		}
	case "webapp":
		agent = "agent_access_point_view"
		if write {
			scene, agent, member = "app_release_and_version", "agent_access_point_manage", false
		}
	case "access":
		scene, agent, member = "app_access_point_view", "agent_access_point_view", false
		if write {
			scene, agent = "app_access_point_manage", "agent_access_point_manage"
		}
	case "agent_api", "keys", "delete_key", "service_api", "reset":
		scene, agent, member = "app_release_and_version", "agent_access_point_view", kind == "agent_api" && !write
		if write {
			agent = "agent_access_point_manage"
			if kind != "keys" && !s.Auth.Config.RBACEnabled && c.Workspace.Role != "owner" && c.Workspace.Role != "admin" {
				return sc, identity.Reject(403, "forbidden", "insufficient workspace role")
			}
		}
	default:
		return sc, domain.ErrInvalid
	}
	if s.Auth.Config.RBACEnabled && c.App.Mode == "agent" && c.App.AgentID == "" {
		return sc, identity.ErrOpenApp
	}
	allowed, err := s.Auth.OpenAppPermission(ctx, c, scene, agent, member)
	if err != nil {
		if kind == "access" {
			return sc, commercial.ErrWebAppAccess
		}
		return sc, err
	}
	if !allowed {
		if kind == "access" {
			return sc, domain.ErrAccessDenied
		}
		if !s.Auth.Config.RBACEnabled {
			return sc, identity.Reject(403, "forbidden", "insufficient workspace role")
		}
		return sc, domain.ErrForbidden
	}
	return domain.Scope{Tenant: c.App.TenantID, App: c.App.AppID, Account: c.Account, Agent: c.App.AgentID}, nil
}

func (s *Service) ConsoleSetting(ctx context.Context, scope domain.Scope, kind string, write bool) (domain.SettingsChange, error) {
	var empty domain.SettingsChange
	sub, ok := identity.Console(ctx)
	if !ok || sub.ID != scope.Tenant || sub.AccountID != scope.Account {
		return empty, domain.ErrForbidden
	}
	app, err := s.Auth.Accounts.OpenApp(ctx, scope.App)
	if err != nil {
		return empty, err
	}
	if app.TenantID != scope.Tenant {
		return empty, domain.ErrMissing
	}
	caller := identity.OpenCaller{Account: scope.Account, App: &app, Workspace: &sub.Workspace}
	if _, err = s.OpenSettingScope(ctx, caller, kind, write); err != nil {
		return empty, err
	}
	return domain.SettingsChange{Mode: app.Mode, AgentID: app.AgentID}, nil
}

func (s *Service) SetWebAccess(ctx context.Context, app string, change commercial.WebAccess) error {
	if !change.Known() {
		return domain.ErrInvalid
	}
	if change.Mode == "public" && !s.Auth.Config.PublicAccess {
		return domain.ErrPublicAccess
	}
	if err := s.Auth.Enterprise.SetWebAppAccess(ctx, app, change); err != nil {
		return commercial.ErrWebAppAccess
	}
	return nil
}
