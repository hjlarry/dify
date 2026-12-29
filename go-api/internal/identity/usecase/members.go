package usecase

import (
	"context"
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
