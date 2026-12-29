package usecase

import (
	"context"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) Members(ctx context.Context, sc domain.ConsoleSubject, q domain.MemberQuery) (domain.MemberList, error) {
	members, err := c.Accounts.Members(ctx, sc.ID, strings.TrimRight(c.Config.ConsoleAPIURL, "/"), q)
	if err != nil || len(members.Accounts) == 0 {
		return members, err
	}
	var roles map[string][]commercial.MemberRole
	if c.Config.RBACEnabled {
		if c.Enterprise == nil {
			return domain.MemberList{}, domain.ErrUnavailable
		}
		ids := make([]string, len(members.Accounts))
		for i, m := range members.Accounts {
			ids[i] = m.ID
		}
		roles, err = c.Enterprise.MemberRoles(ctx, sc.ID, sc.AccountID, ids, q.Language)
		if err != nil {
			return domain.MemberList{}, err
		}
	}
	for i := range members.Accounts {
		m := &members.Accounts[i]
		if c.Config.RBACEnabled {
			m.Roles = append([]commercial.MemberRole{}, roles[m.ID]...)
		} else {
			m.Roles = []commercial.MemberRole{{ID: m.Role, Name: m.Role}}
		}
	}
	return members, nil
}

func (c *Console) manageMembers(ctx context.Context, sc domain.ConsoleSubject, tenant string) error {
	denied := domain.Reject(403, "forbidden", "Access denied.")
	if sc.ID != tenant {
		return denied
	}
	perms, err := c.Permissions(ctx, sc, commercial.Resources{})
	if err != nil {
		return err
	}
	if !slices.Contains(perms.Workspace.Keys, "workspace.member.manage") {
		return denied
	}
	return nil
}

func (c *Console) PendingInvitations(ctx context.Context, sc domain.ConsoleSubject, tenant string) ([]domain.PendingInvitation, error) {
	if err := c.manageMembers(ctx, sc, tenant); err != nil {
		return nil, err
	}
	pending, err := c.Sessions.PendingInvitations(ctx, tenant)
	if err != nil || len(pending) == 0 {
		return pending, err
	}
	ids := make([]string, len(pending))
	for i, v := range pending {
		ids[i] = v.AccountID
	}
	emails, err := c.Accounts.NonmemberEmails(ctx, tenant, ids)
	if err != nil {
		return nil, err
	}
	out := pending[:0]
	for _, v := range pending {
		if emails[v.AccountID] == v.Email {
			out = append(out, v)
		}
	}
	return out, nil
}
