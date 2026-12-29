package usecase

import (
	"context"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func (c *Console) AccessMatrix(ctx context.Context, target commercial.AccessTarget, q commercial.RoleQuery) (commercial.AccessMatrix, error) {
	out, err := c.Enterprise.AccessMatrix(ctx, target, q)
	if err != nil {
		return commercial.AccessMatrix{}, err
	}
	var accounts []*commercial.PolicyAccount
	for i := range out.Items {
		for j := range out.Items[i].Accounts {
			accounts = append(accounts, &out.Items[i].Accounts[j].PolicyAccount)
		}
	}
	if err = c.fillPolicyAccounts(ctx, target.Tenant, accounts); err != nil {
		return commercial.AccessMatrix{}, err
	}
	return out, nil
}

func (c *Console) fillPolicyAccounts(ctx context.Context, tenant string, accounts []*commercial.PolicyAccount) error {
	groups := map[string][]*commercial.PolicyAccount{}
	var ids []string
	for _, a := range accounts {
		id, err := uuid.Parse(strings.TrimSpace(a.ID))
		if err != nil {
			continue
		}
		key := id.String()
		if _, ok := groups[key]; !ok {
			ids = append(ids, key)
		}
		groups[key] = append(groups[key], a)
	}
	if len(ids) == 0 {
		return nil
	}
	profiles, err := c.Accounts.PolicyProfiles(ctx, tenant, ids)
	if err != nil {
		return err
	}
	for id, p := range profiles {
		for _, a := range groups[id] {
			if a.Name == "" {
				a.Name = p.Name
			}
			a.Email = p.Email
			a.Avatar = ""
			if p.Avatar != nil {
				a.Avatar = *p.Avatar
			}
		}
	}
	return nil
}

// The maintainer moves to the front only when already on this page.
func (c *Console) PolicyUsers(ctx context.Context, t commercial.AccessTarget, q commercial.RoleQuery) (commercial.PolicyUsers, error) {
	out, err := c.Enterprise.PolicyUsers(ctx, t, q)
	if err != nil {
		return commercial.PolicyUsers{}, err
	}
	if t.Kind != "agent" && len(out.Data) > 1 {
		id, err := c.Accounts.PolicyMaintainer(ctx, t.Tenant, t.Kind, t.Resource)
		if err != nil {
			return commercial.PolicyUsers{}, err
		}
		for i, item := range out.Data {
			if id != "" && strings.TrimSpace(item.Account.ID) == id {
				copy(out.Data[1:i+1], out.Data[:i])
				out.Data[0] = item
				break
			}
		}
	}
	accounts := make([]*commercial.PolicyAccount, len(out.Data))
	for i := range out.Data {
		accounts[i] = &out.Data[i].Account
	}
	if err = c.fillPolicyAccounts(ctx, t.Tenant, accounts); err != nil {
		return commercial.PolicyUsers{}, err
	}
	return out, nil
}
