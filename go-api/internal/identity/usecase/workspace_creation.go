package usecase

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) checkWorkspaceCreation(ctx context.Context) error {
	return c.checkWorkspace(ctx, true)
}

func (c *Console) checkWorkspace(ctx context.Context, selfService bool) error {
	allowed := !selfService || c.Config.AllowCreateWorkspace
	if c.Config.EnterpriseEnabled {
		info, err := c.Enterprise.SystemInfo(ctx)
		if err != nil {
			return err
		}
		if v, exists := info["IsAllowCreateWorkspace"]; selfService && exists {
			allowed, _ = v.(bool)
		}
		if allowed {
			license, ok := info["License"].(fields)
			if !ok && info["License"] != nil {
				return domain.ErrUnavailable
			}
			if _, err = licenseRoom(license["workspaces"], 1, domain.ErrWorkspaceLimit); err != nil {
				return err
			}
		}
	}
	if !allowed {
		return domain.ErrWorkspaceCreationDenied
	}
	return nil
}

// Conditional creation may discover an existing workspace after locking
// the owner. Defer limits and role writes until the store confirms creation.
func (c *Console) withOwnerWorkspace(ctx context.Context, owner, name string, create func(context.Context, domain.OwnerWorkspace) error) error {
	workspace := domain.OwnerWorkspace{ID: uuid.NewString(), Name: name}
	return c.provisionWorkspace(ctx, owner, workspace, true, create)
}

func (c *Console) provisionWorkspace(ctx context.Context, owner string, workspace domain.OwnerWorkspace, selfService bool, create func(context.Context, domain.OwnerWorkspace) error) error {
	prepared := false
	provision := func(ctx context.Context, verify func(context.Context) error) error {
		workspace.Prepare = func(ctx context.Context) error {
			if owner != "" {
				if err := c.checkWorkspace(ctx, selfService); err != nil {
					return err
				}
			}
			prepared = true
			return verify(ctx)
		}
		workspace.BeforeCommit = func(ctx context.Context) error {
			if owner != "" && c.Config.RBACEnabled {
				ids, err := c.roleIDs(ctx, workspace.ID, owner)
				if err != nil {
					return err
				}
				if ids["owner"] == "" {
					return domain.ErrUnavailable
				}
				if err = verify(ctx); err != nil {
					return err
				}
				if _, err = c.Enterprise.ReplaceRoles(ctx, workspace.ID, owner, owner, "", []string{ids["owner"]}); err != nil {
					return err
				}
			}
			return verify(ctx)
		}
		return create(ctx, workspace)
	}
	var err error
	if owner != "" && c.Config.EnterpriseEnabled {
		err = c.Sessions.WithWorkspaceQuota(ctx, provision)
	} else {
		err = provision(ctx, func(ctx context.Context) error { return ctx.Err() })
	}
	if err == nil && prepared {
		c.workspaceCreated(ctx, workspace.ID)
	}
	return err
}

// Workspace activation is available before the user has a tenant, so
// validate the account and CSRF token without requiring a membership.
func (c *Console) ActivationAccount(ctx context.Context, access, header, cookie string) (string, error) {
	if err := c.RequireInstalled(ctx); err != nil {
		return "", err
	}
	id, err := c.sessionAccount(ctx, access, header, cookie, true)
	if err != nil {
		return "", err
	}
	if c.Config.Edition != "CLOUD" {
		return "", domain.Reject(404, "not_found", "Not Found")
	}
	return id, nil
}

func (c *Console) sessionAccount(ctx context.Context, access, header, cookie string, csrf bool) (string, error) {
	id, err := c.verifiedAccount(access, header, cookie, csrf)
	if err != nil {
		return "", err
	}
	status, err := c.Accounts.SessionStatus(ctx, id)
	if err != nil {
		return "", err
	}
	if status != "active" && status != "uninitialized" {
		return "", domain.ErrSession
	}
	return id, nil
}

func (c *Console) ActivateWorkspace(ctx context.Context, account, name string) (domain.WorkspaceActivation, error) {
	var out domain.WorkspaceActivation
	err := c.withOwnerWorkspace(ctx, account, name, func(ctx context.Context, w domain.OwnerWorkspace) error {
		var err error
		out, err = c.Accounts.ActivateWorkspace(ctx, account, w)
		return err
	})
	return out, err
}

// ProvisionWorkspace is invoked by the administrative API. Ownerless
// creation bypasses the licensed seat check and does not assign a role.
func (c *Console) ProvisionWorkspace(ctx context.Context, id, name string, ownerEmail *string) (domain.ProvisionedWorkspace, error) {
	var out domain.ProvisionedWorkspace
	var owner string
	var err error
	if ownerEmail != nil {
		owner, err = c.Accounts.ProvisioningOwner(ctx, *ownerEmail)
		if err != nil {
			return out, err
		}
		if err = c.checkWorkspace(ctx, false); err != nil {
			return out, err
		}
	}
	if id == "" {
		id = uuid.NewString()
	}
	workspace := domain.OwnerWorkspace{ID: id, Name: name}
	err = c.provisionWorkspace(ctx, owner, workspace, false, func(ctx context.Context, in domain.OwnerWorkspace) error {
		result, err := c.Accounts.ProvisionWorkspace(ctx, owner, in)
		out = result
		return err
	})
	return out, err
}

func (c *Console) workspaceCreated(ctx context.Context, id string) {
	if c.Config.EnterpriseEnabled {
		notify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if err := c.Sessions.QueueWorkspaceSync(notify, id); err != nil {
			slog.WarnContext(ctx, "workspace created but credential sync was not queued", "workspace_id", id)
		}
	}
}
