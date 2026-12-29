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
	return c.liveInvitations(ctx, tenant)
}

func (c *Console) liveInvitations(ctx context.Context, tenant string) ([]domain.PendingInvitation, error) {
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

func (c *Console) RevokePending(ctx context.Context, sc domain.ConsoleSubject, tenant, email string) error {
	if err := c.manageMembers(ctx, sc, tenant); err != nil {
		return err
	}
	email = strings.ToLower(email)
	return c.Sessions.WithInvitations(ctx, tenant, func(ctx context.Context) error {
		account, err := c.Accounts.InviteAccount(ctx, tenant, email)
		if err != nil {
			return err
		}
		if account.Status == "pending" && account.Role != "" && account.Role != "owner" {
			return c.removeMember(ctx, sc, account.ID, true)
		}
		pending, err := c.liveInvitations(ctx, tenant)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(pending, func(v domain.PendingInvitation) bool { return strings.EqualFold(v.Email, email) }) {
			return domain.ErrPendingMissing
		}
		return c.Sessions.ReplaceInvitations(ctx, domain.Invitation{WorkspaceID: tenant, AccountID: account.ID, Email: email}, nil, c.Config.InviteTTL)
	})
}
