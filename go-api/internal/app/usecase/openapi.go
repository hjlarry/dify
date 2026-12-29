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
