package usecase

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) checkWorkspaceCreation(ctx context.Context) error {
	allowed := c.Config.AllowCreateWorkspace
	if c.Config.EnterpriseEnabled {
		info, err := c.Enterprise.SystemInfo(ctx)
		if err != nil {
			return err
		}
		if v, exists := info["IsAllowCreateWorkspace"]; exists {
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
	provision := func(ctx context.Context, verify func(context.Context) error) error {
		workspace := domain.OwnerWorkspace{ID: uuid.NewString(), Name: name}
		workspace.Prepare = func(ctx context.Context) error {
			if err := c.checkWorkspaceCreation(ctx); err != nil {
				return err
			}
			return verify(ctx)
		}
		workspace.BeforeCommit = func(ctx context.Context) error {
			if c.Config.RBACEnabled {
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
	if c.Config.EnterpriseEnabled {
		return c.Sessions.WithWorkspaceQuota(ctx, provision)
	}
	return provision(ctx, func(ctx context.Context) error { return ctx.Err() })
}
