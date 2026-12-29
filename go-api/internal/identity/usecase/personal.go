package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func (c *Console) PersonalGrant(ctx context.Context, secret string) (domain.PersonalGrant, error) {
	id := crypto.PersonalID(secret)
	if id == "" {
		return domain.PersonalGrant{}, domain.ErrPersonalInvalid
	}
	if c.Config.SecretKey == "" {
		return domain.PersonalGrant{}, domain.ErrUnavailable
	}
	return c.Accounts.AuthenticatePersonal(ctx, id, func(owner, digest string) bool {
		return crypto.VerifyPersonal(c.Config.SecretKey, id, owner, secret, digest)
	})
}

func (c *Console) PersonalPage(ctx context.Context, account, token string, page, limit int) ([]domain.PersonalDetails, int64, error) {
	details, n, err := c.Accounts.PersonalPage(ctx, account, token, page, limit)
	if err != nil {
		return nil, 0, err
	}
	var ids []string
	for _, row := range details {
		for _, r := range row.Resources {
			if r.Available && r.Kind != "app_deployment" {
				ids = append(ids, r.ID)
			}
		}
	}
	var visible []domain.PersonalResource
	if len(ids) != 0 {
		visible, err = c.PersonalResources(ctx, account, domain.PersonalFilter{Wanted: ids, Limit: 2 * len(ids)})
		if err != nil {
			return nil, 0, err
		}
	}
	projectPersonal(details, visible)
	return details, n, nil
}

// Saved references survive loss of access so the owner can remove them.
// Only replace the snapshot when the same resource is still visible in
// the workspace recorded at grant time.
func projectPersonal(details []domain.PersonalDetails, visible []domain.PersonalResource) {
	live := make(map[domain.PersonalRef]domain.PersonalResource, len(visible))
	for _, r := range visible {
		live[r.PersonalRef] = r
	}
	for i := range details {
		d := &details[i]
		d.Token.ResourceCount, d.Token.WorkspaceCount = len(d.Resources), len(d.Workspaces)
		d.Token.Unavailable = 0
		for _, w := range d.Workspaces {
			if !w.Available {
				d.Token.Unavailable++
			}
		}
		for j := range d.Resources {
			r := &d.Resources[j]
			if r.Available {
				if v, ok := live[r.PersonalRef]; ok && v.Tenant == r.Tenant {
					*r = v
					continue
				}
				reason := "access_removed"
				if r.Kind == "app_deployment" && !r.Current {
					reason = "workspace_not_current"
				}
				r.Available, r.Reason = false, &reason
			}
			if r.Reason == nil || *r.Reason != "workspace_not_current" {
				d.Token.Unavailable++
			}
		}
		if d.Token.Unavailable != 0 && d.Token.Status == "active" {
			d.Token.Status = "access_issue"
		}
	}
}
