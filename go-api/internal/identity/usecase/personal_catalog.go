package usecase

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) PersonalAccount(ctx context.Context, access, header, cookie string) (string, error) {
	if access == "" {
		return "", domain.Reject(401, "unauthorized", "This action requires a browser session.")
	}
	id, err := c.verifiedAccount(access, header, cookie, true)
	if err != nil {
		return "", err
	}
	if err = c.Accounts.ActiveAccount(ctx, id); err != nil {
		return "", err
	}
	return id, nil
}

func (c *Console) PersonalWorkspaces(ctx context.Context, account, keyword string) ([]domain.PersonalWorkspace, error) {
	rows, err := c.Accounts.Workspaces(ctx, account)
	if err != nil {
		return nil, err
	}
	keyword = strings.ToLower(keyword)
	out := make([]domain.PersonalWorkspace, 0, len(rows))
	for _, w := range rows {
		if strings.Contains(strings.ToLower(w.Name), keyword) || strings.Contains(w.ID, keyword) {
			out = append(out, domain.PersonalWorkspace{ID: w.ID, Name: w.Name, Available: true, Role: &w.Role})
		}
	}
	slices.SortFunc(out, func(a, b domain.PersonalWorkspace) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Each workspace supplies at most the requested prefix. Merge before
// slicing so the cursor is stable even if several workspaces share names.
func (c *Console) PersonalResources(ctx context.Context, account string, f domain.PersonalFilter) ([]domain.PersonalResource, error) {
	rows, err := c.Accounts.Workspaces(ctx, account)
	if err != nil {
		return nil, err
	}
	out := []domain.PersonalResource{}
	f.RBAC = c.Config.RBACEnabled
	for _, w := range rows {
		sub := domain.ConsoleSubject{AccountID: account, Workspace: w}
		p, err := c.Permissions(ctx, sub, commercial.Resources{})
		if err != nil {
			return nil, err
		}
		if f.Kind != "dataset" {
			if f.Apps, err = c.VisibleApps(ctx, sub, p); err != nil {
				return nil, err
			}
		}
		if f.Kind != "app" && f.RBAC {
			if f.Datasets, err = c.VisibleDatasets(ctx, sub, p); err != nil {
				return nil, err
			}
		}
		search := f
		if f.Keyword != "" && strings.Contains(strings.ToLower(w.Name+" "+w.ID), strings.ToLower(f.Keyword)) {
			search.Keyword = ""
		}
		items, err := c.Accounts.PersonalCandidates(ctx, sub, search)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
	}
	slices.SortFunc(out, func(a, b domain.PersonalResource) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Tenant, b.Tenant))
	})
	return out, nil
}
