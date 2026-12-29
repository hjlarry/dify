package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// The app, never a workspace_id query parameter or browser session, selects
// the workspace. Bound keys already passed their live binding check.
func (c *Console) authorizeOpenApp(ctx context.Context, caller *domain.OpenCaller, action domain.OpenAppAction, id string) error {
	target, err := c.Accounts.OpenApp(ctx, id)
	if caller.Resource != nil {
		if err != nil {
			if errors.Is(err, domain.ErrOpenApp) {
				return domain.ErrOpenResource
			}
			return err
		}
		if action == domain.ManageApp || action == domain.AccountApp || caller.Resource.Workspace.ID != target.TenantID || target.TenantStatus != "normal" || !target.Enabled {
			return domain.ErrOpenResource
		}
		caller.App = &target
		return nil
	}
	if err != nil {
		return err
	}
	caller.App = &target
	if !target.Enabled && action != domain.ManageApp {
		return domain.ErrOpenAPIDisabled
	}
	if caller.External() {
		if action == domain.JobApp {
			return nil
		}
		if action == domain.ManageApp || action == domain.AccountApp {
			return domain.Reject(403, "forbidden", "unsupported_token_type")
		}
		mode, err := c.webPolicy(ctx, target.AppID)
		if err != nil {
			return domain.ErrAppAccessUnknown
		}
		if mode != "public" && mode != "sso_verified" {
			return domain.Reject(403, "forbidden", "subject_not_allowed_for_access_mode")
		}
		return nil
	}
	if target.TenantStatus == "" || target.TenantStatus == "archive" {
		return domain.Reject(403, "forbidden", "workspace unavailable")
	}
	if caller.Account == "" {
		return domain.ErrOpenWorkspace
	}
	w, err := c.Accounts.OpenWorkspace(ctx, caller.Account, target.TenantID)
	if err != nil {
		return err
	}
	if w.Role == "" {
		return domain.ErrOpenWorkspace
	}
	if w.Status == "archive" {
		return domain.Reject(403, "forbidden", "workspace unavailable")
	}
	if b := caller.OAuth; b != nil && b.Tenant != "" && b.Tenant != w.ID {
		return domain.Reject(403, "forbidden", "workspace_not_granted")
	}
	if p := caller.Personal; p != nil {
		if action == domain.ManageApp {
			if !p.AllowsWorkspace(w.ID) {
				return domain.Reject(403, "forbidden", "Workspace is outside the PAT scope.")
			}
			if w.Status != "normal" {
				return domain.Reject(403, "forbidden", "Current workspace membership is unavailable.")
			}
		} else if !p.AllowsResource("app", target.AppID) {
			return domain.Reject(403, "forbidden", "App is outside the PAT scope.")
		}
	}
	caller.Workspace = &w
	if action == domain.ManageApp || action == domain.AccountApp || action == domain.JobApp {
		return nil
	} // The operation checks its own editor or administrator permission.
	if action == domain.DescribeApp {
		if view, _ := c.OpenAppPermission(ctx, *caller, "app_view_layout", "agent_preview", true); view {
			return nil
		}
	}
	var webErr error
	if c.Config.Edition == "ENTERPRISE" {
		var allowed bool
		allowed, webErr = c.Enterprise.CheckAppAccess(ctx, w.ID, target.AppID, caller.Account, "account")
		if webErr == nil && allowed {
			return nil
		}
	} else {
		return nil
	}
	allowed, err := c.OpenAppPermission(ctx, *caller, "app_test_and_run", "agent_test_and_run", false)
	if err == nil && allowed {
		return nil
	}
	if err != nil || webErr != nil {
		return domain.ErrAppAccessUnknown
	}
	return domain.ErrPrivateApp
}

// OpenAppPermission uses the bound agent's creator and permission scene
// for an Agent App. An archived agent still owns the permission boundary.
func (c *Console) OpenAppPermission(ctx context.Context, caller domain.OpenCaller, appScene, agentScene string, anyMember bool) (bool, error) {
	w, a := caller.Workspace, caller.App
	if w == nil || a == nil || w.Role == "" || w.ID != a.TenantID || caller.Account == "" || w.Status != "normal" {
		return false, nil
	}
	if !c.Config.RBACEnabled {
		return anyMember || w.Role == "editor" || w.Role == "admin" || w.Role == "owner", nil
	}
	kind, id, scene := "app", a.AppID, appScene
	if a.AgentID != "" {
		kind, id, scene = "agent", a.AgentID, agentScene
	}
	if scene == "" {
		return false, nil
	}
	if a.Maintainer == caller.Account {
		return true, nil
	}
	return c.Enterprise.CheckAccess(ctx, w.ID, caller.Account, scene, kind, id)
}

// Resolve external actors from their admitted login only. A caller cannot
// choose a session ID in a run, pause, stop, or event-stream payload.
func (c *Console) mountOpenEndUser(ctx context.Context, caller *domain.OpenCaller) error {
	var session string
	switch {
	case caller.Resource != nil && caller.Key != nil:
		session = "resource-token:" + caller.Key.Token
	case caller.External() && caller.OAuth.Email != "":
		session = caller.OAuth.Email
	default:
		return domain.Reject(401, "unauthorized", "missing context for external user resolution")
	}
	target := caller.App
	id, err := c.Accounts.OpenEndUser(ctx, target.TenantID, target.AppID, session)
	if err != nil {
		return err
	}
	target.EndUserID, target.SessionID = id, session
	return nil
}
