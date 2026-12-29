package usecase

import (
	"context"
	"math"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func licenseRoom(raw any, required int64, missing error) (int64, error) {
	if raw == nil {
		return -1, nil
	}
	value, ok := raw.(fields)
	if !ok {
		return 0, domain.ErrUnavailable
	}
	enabled, valid := value["enabled"].(bool)
	if !valid {
		return 0, domain.ErrUnavailable
	}
	if !enabled {
		return -1, nil
	}
	limit, ok := value["limit"].(float64)
	if !ok || limit < 0 || limit > 1<<53 || math.Trunc(limit) != limit {
		return 0, domain.ErrUnavailable
	}
	if limit == 0 {
		return -1, nil
	}
	used, ok := value["used"].(float64)
	if !ok || used < 0 || used > 1<<53 || math.Trunc(used) != used {
		return 0, domain.ErrUnavailable
	}
	if int64(limit)-int64(used) < required {
		return 0, missing
	}
	return int64(limit), nil
}

func (c *Console) accountCapacity(ctx context.Context, n int64, missing error) error {
	if !c.Config.EnterpriseEnabled || n == 0 {
		return nil
	}
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return err
	}
	license, _ := info["License"].(fields)
	_, err = licenseRoom(license["licensedSeats"], n, missing)
	return err
}

func (c *Console) workspaceCapacity(ctx context.Context, tenant string, n int64, missing error) (int64, error) {
	info, err := c.Enterprise.WorkspaceInfo(ctx, tenant)
	if err != nil {
		return 0, err
	}
	return licenseRoom(info["WorkspaceMembers"], n, missing)
}

func (c *Console) memberQuota(ctx context.Context, tenant string) (commercial.Quota, error) {
	ent, err := c.SaaS.Subscription(ctx, tenant, true)
	if err != nil {
		return commercial.Quota{}, err
	}
	quota, ok := ent.Quotas["members"]
	if !ok {
		return commercial.Quota{}, domain.ErrUnavailable
	}
	return quota, nil
}

// OpenAPI checks the reported count before processing even a reinvitation.
func (c *Console) CheckInvitationQuota(ctx context.Context, tenant string) error {
	if c.Config.BillingEnabled {
		q, err := c.memberQuota(ctx, tenant)
		if err != nil {
			return err
		}
		if q.Limit > 0 && q.Size >= float64(q.Limit) {
			return domain.ErrMemberLimit
		}
	}
	if c.Config.EnterpriseEnabled {
		_, err := c.workspaceCapacity(ctx, tenant, 1, domain.ErrMemberLicense)
		return err
	}
	return nil
}

type invitePlan struct {
	Email   string
	Account domain.InviteAccount
}

// Under the invitation lease, count unique live reservations in addition to
// existing joins. Reissuing a link for a reserved address uses no extra seat.
func (c *Console) admitInvitations(ctx context.Context, tenant string, plans []invitePlan) error {
	if !c.Config.BillingEnabled && !c.Config.EnterpriseEnabled {
		return nil
	}
	pending, err := c.liveInvitations(ctx, tenant)
	if err != nil {
		return err
	}
	reserved := map[string]bool{}
	for _, p := range pending {
		reserved[strings.ToLower(p.Email)] = true
	}
	var members, accounts int64
	for _, plan := range plans {
		a := plan.Account
		if a.ID == "" {
			accounts++
			members++
		} else if a.Role == "" && !reserved[strings.ToLower(a.Email)] {
			members++
		}
	}
	if members == 0 {
		return nil
	}
	additional := int64(len(pending)) + members
	if c.Config.EnterpriseEnabled {
		if _, err = c.workspaceCapacity(ctx, tenant, additional, domain.ErrMemberLicense); err != nil {
			return err
		}
		return c.accountCapacity(ctx, accounts, domain.ErrSeatLimit)
	}
	q, err := c.memberQuota(ctx, tenant)
	if err != nil || q.Limit <= 0 {
		return err
	}
	count, err := c.Accounts.CountMembers(ctx, tenant)
	if err != nil {
		return err
	}
	if count+additional > q.Limit {
		return domain.ErrMemberLimit
	}
	return nil
}
