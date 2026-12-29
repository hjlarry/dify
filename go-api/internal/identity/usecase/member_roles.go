package usecase

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) CheckPaidWorkspace(ctx context.Context, tenant string) error {
	if c.Config.Edition != "CLOUD" {
		return nil
	}
	info, err := c.SaaS.Subscription(ctx, tenant, false)
	if err != nil {
		return err
	}
	if info.Plan != "professional" && info.Plan != "team" {
		return domain.Reject(403, "paid_plan_required", "This feature requires a paid plan.")
	}
	return nil
}

func (c *Console) CheckMemberManager(ctx context.Context, sc domain.ConsoleSubject, scene string) error {
	if c.Config.RBACEnabled {
		ok, err := c.Enterprise.CheckAccess(ctx, sc.ID, sc.AccountID, scene, "", "")
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	} else if sc.Role == "owner" || sc.Role == "admin" {
		return nil
	}
	return domain.Reject(403, "forbidden", "Access denied.")
}

func (c *Console) MemberTarget(ctx context.Context, sc domain.ConsoleSubject, id string) (domain.MemberTarget, error) {
	member, err := uuid.Parse(id)
	if err != nil {
		return domain.MemberTarget{}, domain.ErrMemberMissing
	}
	return c.Accounts.MemberTarget(ctx, sc.ID, sc.AccountID, member.String())
}

func (c *Console) ChangeMemberRole(ctx context.Context, sc domain.ConsoleSubject, id, role string) error {
	if c.Config.RBACEnabled {
		if err := c.CheckPaidWorkspace(ctx, sc.ID); err != nil {
			return err
		}
	}
	if role == "dataset_operator" && !c.Config.DatasetOperators {
		return domain.ErrMemberInvalidRole
	}
	m, err := c.MemberTarget(ctx, sc, id)
	if err != nil {
		return err
	}
	if err = m.CanChangeRole(role, c.Config.RBACEnabled); err != nil {
		return err
	}
	if c.Config.RBACEnabled {
		ok, err := c.Enterprise.CheckPermission(ctx, sc.ID, sc.AccountID, "workspace.role.manage", "")
		if err != nil {
			return err
		}
		if !ok {
			return domain.ErrMemberDenied
		}
		if err = c.syncMemberRole(ctx, m, role); err != nil {
			return err
		}
	}
	// Remote calls run before taking row locks. The repository rechecks
	// both memberships, including replaced join IDs, at commit time.
	return c.Accounts.ChangeMemberRole(ctx, m, role, c.Config.RBACEnabled)
}

func boundOwner(roles commercial.BoundRoles) bool {
	return slices.ContainsFunc(roles.Roles, func(r commercial.RBACRole) bool { return r.System() && r.Tag == "owner" })
}

func (c *Console) roleIDs(ctx context.Context, tenant, actor string) (map[string]string, error) {
	roles, err := c.Enterprise.WorkspaceRoles(ctx, tenant, actor, commercial.RoleQuery{Page: 1, Limit: 100})
	if err != nil {
		return nil, err
	}
	ids := map[string]string{}
	for _, r := range roles.Data {
		if !r.System() || r.Tag == "" {
			continue
		}
		if old := ids[r.Tag]; old != "" && old != r.ID {
			return nil, domain.ErrUnavailable
		}
		ids[r.Tag] = r.ID
	}
	return ids, nil
}

func (c *Console) syncMemberRole(ctx context.Context, m domain.MemberTarget, role string) error {
	bound, err := c.Enterprise.BoundRoles(ctx, m.Tenant, m.Actor, m.Member, "")
	if err != nil {
		return err
	}
	if boundOwner(bound) {
		return domain.ErrMemberDenied
	}
	ids, err := c.roleIDs(ctx, m.Tenant, m.Actor)
	if err != nil {
		return err
	}
	if ids[role] == "" {
		return domain.ErrUnavailable
	}
	if role == "owner" {
		previous, err := c.Enterprise.BoundRoles(ctx, m.Tenant, m.Actor, m.Actor, "")
		if err != nil {
			return err
		}
		if !boundOwner(previous) {
			return domain.ErrMemberDenied
		}
		var retained []string
		for _, r := range previous.Roles {
			if r.ID != ids["owner"] {
				retained = append(retained, r.ID)
			}
		}
		if len(retained) == len(previous.Roles) {
			return domain.ErrUnavailable
		}
		if len(retained) == 0 {
			if ids["no_access"] == "" {
				return domain.ErrUnavailable
			}
			retained = []string{ids["no_access"]}
		}
		if _, err = c.Enterprise.ReplaceRoles(ctx, m.Tenant, m.Actor, m.Actor, "", retained); err != nil {
			return err
		}
	}
	_, err = c.Enterprise.ReplaceRoles(ctx, m.Tenant, m.Actor, m.Member, "", []string{ids[role]})
	return err
}
