package usecase

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// The role picker uses the legacy product permission matrix. Individual
// member details also include agent grants and deduplicate repeated keys.
func legacyRole(name string, tenant *string, member bool) commercial.RBACRole {
	p := builtin[name]
	r := commercial.RBACRole{ID: name, Tenant: tenant, Name: name, Builtin: true, Type: "workspace", Category: "global_system_default"}
	if name == "owner" {
		r.Tag = name
	}
	keys := []string{p.workspace, p.app, p.dataset}
	if member {
		r.Type, r.Category, r.Tag = "", "", name
		keys = append(keys, p.agent)
	} else if name == "dataset_operator" {
		keys = []string{p.workspace, p.dataset}
	}
	for _, key := range strings.Fields(strings.Join(keys, " ")) {
		if !member || !slices.Contains(r.Keys, key) {
			r.Keys = append(r.Keys, key)
		}
	}
	return r
}

func (c *Console) ListRoles(ctx context.Context, sc domain.ConsoleSubject, q commercial.RoleQuery) (commercial.RoleList, error) {
	if c.Config.RBACEnabled {
		if err := c.CheckMemberManager(ctx, sc, "workspace_role_manage"); err != nil {
			return commercial.RoleList{}, err
		}
		q.Billing = &c.Config.BillingEnabled
		return c.Enterprise.WorkspaceRoles(ctx, sc.ID, sc.AccountID, q)
	}
	names := []string{"admin", "editor", "normal"}
	if q.IncludeOwner != nil && *q.IncludeOwner == 1 {
		names = append([]string{"owner"}, names...)
	}
	if c.Config.DatasetOperators {
		names = append(names, "dataset_operator")
	}
	if q.Reverse != nil && *q.Reverse {
		slices.Reverse(names)
	}
	total := len(names)
	limit, page := q.Limit, max(q.Page, 1)
	if limit == 0 {
		limit = total
	}
	info := commercial.RBACPage{Total: total, Limit: limit, Page: page, Pages: (total + limit - 1) / limit}
	list := commercial.RoleList{Pagination: &info, Data: []commercial.RBACRole{}}
	if page <= info.Pages {
		start := (page - 1) * limit
		for _, name := range names[start:min(start+limit, total)] {
			empty := ""
			list.Data = append(list.Data, legacyRole(name, &empty, false))
		}
	}
	return list, nil
}

func (c *Console) MemberRoles(ctx context.Context, sc domain.ConsoleSubject, id, lang string) (commercial.BoundRoles, error) {
	member, err := uuid.Parse(id)
	if err != nil {
		return commercial.BoundRoles{}, domain.ErrMemberMissing
	}
	if c.Config.RBACEnabled {
		return c.Enterprise.BoundRoles(ctx, sc.ID, sc.AccountID, member.String(), lang)
	}
	out := commercial.BoundRoles{Account: member.String(), Roles: []commercial.RBACRole{}}
	m, err := c.Accounts.MemberTarget(ctx, sc.ID, sc.AccountID, out.Account)
	if errors.Is(err, domain.ErrMemberMissing) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Roles = append(out.Roles, legacyRole(m.Role, &sc.ID, true))
	return out, nil
}

func (c *Console) ReplaceMemberRoles(ctx context.Context, sc domain.ConsoleSubject, id, lang string, ids []string) (commercial.BoundRoles, error) {
	var out commercial.BoundRoles
	if err := c.CheckMemberManager(ctx, sc, "workspace_member_manage"); err != nil {
		return out, err
	}
	if c.Config.RBACEnabled {
		if err := c.CheckPaidWorkspace(ctx, sc.ID); err != nil {
			return out, err
		}
		m, err := c.MemberTarget(ctx, sc, id)
		if err != nil {
			return out, err
		}
		out, err = c.Enterprise.ReplaceRoles(ctx, sc.ID, sc.AccountID, m.Member, lang, ids)
		if err != nil {
			return out, err
		}
		return out, c.Accounts.InvalidateRoles(ctx, sc.ID, m.Member)
	}
	if len(ids) != 1 {
		return out, domain.Reject(400, "invalid_param", "Workspace member role update requires exactly one role.")
	}
	if err := c.ChangeMemberRole(ctx, sc, id, ids[0]); err != nil {
		switch {
		case errors.Is(err, domain.ErrMemberSelf), errors.Is(err, domain.ErrMemberMissing), errors.Is(err, domain.ErrMemberInvalidRole), errors.Is(err, domain.ErrMemberRoleAssigned):
			return out, domain.Reject(400, "invalid_param", err.Error())
		default:
			return out, err
		}
	}
	return c.MemberRoles(ctx, sc, id, lang)
}

func (c *Console) CheckRoleManagement(ctx context.Context, sc domain.ConsoleSubject, write bool) error {
	if !c.Config.RBACEnabled {
		return commercial.ErrRBACUnavailable
	}
	if err := c.CheckMemberManager(ctx, sc, "workspace_role_manage"); err != nil {
		return err
	}
	if write {
		return c.CheckPaidWorkspace(ctx, sc.ID)
	}
	return nil
}

// Enterprise owns role definitions. Only a confirmed update or deletion
// invalidates existing interactive grants. Propagate any local failure.
func (c *Console) SaveRole(ctx context.Context, sc domain.ConsoleSubject, id, lang string, v commercial.RoleMutation) (commercial.RBACRole, error) {
	out, err := c.Enterprise.SaveRole(ctx, sc.ID, sc.AccountID, id, lang, v)
	if err == nil && id != "" {
		err = c.Accounts.InvalidateRoles(ctx, sc.ID, "")
	}
	return out, err
}

func (c *Console) DeleteRole(ctx context.Context, sc domain.ConsoleSubject, id, lang string) error {
	if err := c.Enterprise.DeleteRole(ctx, sc.ID, sc.AccountID, id, lang); err != nil {
		return err
	}
	return c.Accounts.InvalidateRoles(ctx, sc.ID, "")
}
