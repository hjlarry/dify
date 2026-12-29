package usecase

import (
	"context"
	"errors"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type quotaMembers struct{ domain.AccountStore }

func (quotaMembers) CountMembers(context.Context, string) (int64, error) { return 2, nil }
func (quotaMembers) NonmemberEmails(context.Context, string, []string) (map[string]string, error) {
	return map[string]string{"p": "p@example.org"}, nil
}

type quotaLinks struct{ domain.Sessions }

func (quotaLinks) PendingInvitations(context.Context, string) ([]domain.PendingInvitation, error) {
	return []domain.PendingInvitation{{AccountID: "p", Email: "p@example.org"}, {AccountID: "joined", Email: "joined@example.org"}}, nil
}

type inviteQuotas struct {
	commercial.CommunityPorts
	cloud             commercial.Quota
	accounts, members fields
}

func (q *inviteQuotas) Subscription(context.Context, string, bool) (commercial.TenantEntitlements, error) {
	return commercial.TenantEntitlements{Quotas: map[string]commercial.Quota{"members": q.cloud}}, nil
}
func (q *inviteQuotas) SystemInfo(context.Context) (fields, error) {
	return fields{"License": fields{"licensedSeats": q.accounts}}, nil
}
func (q *inviteQuotas) WorkspaceInfo(context.Context, string) (fields, error) {
	return fields{"WorkspaceMembers": q.members}, nil
}

func TestInvitationCapacity(t *testing.T) {
	ctx := t.Context()
	q := &inviteQuotas{cloud: commercial.Quota{Limit: 3, Size: 3}}
	c := Console{Accounts: quotaMembers{}, Sessions: quotaLinks{}, SaaS: q, Enterprise: q}
	c.Config.BillingEnabled = true
	planned := []invitePlan{{Account: domain.InviteAccount{ID: "p", Email: "p@example.org"}}, {Account: domain.InviteAccount{ID: "joined", Role: "editor"}}}
	if err := c.CheckInvitationQuota(ctx, "w"); !errors.Is(err, domain.ErrMemberLimit) {
		t.Fatal(err)
	}
	if err := c.admitInvitations(ctx, "w", planned); err != nil {
		t.Fatal(err)
	}
	planned = append(planned, invitePlan{Email: "new@example.org"})
	if err := c.admitInvitations(ctx, "w", planned); !errors.Is(err, domain.ErrMemberLimit) {
		t.Fatal(err)
	}
	q.cloud.Limit = 4
	if err := c.admitInvitations(ctx, "w", planned); err != nil {
		t.Fatal(err)
	}
	q.cloud.Limit = 0
	inv := domain.Invitation{WorkspaceID: "w", Status: "pending"}
	if limit, err := c.invitationLimit(ctx, inv); err != nil || limit != -1 {
		t.Fatal(limit, err)
	}
	c.Config.BillingEnabled = false
	c.Config.EnterpriseEnabled = true
	q.members = fields{"enabled": true, "limit": 3.0, "used": 2.0}
	q.accounts = fields{"enabled": true, "limit": 100.0, "used": 100.0}
	if err := c.admitInvitations(ctx, "w", planned); !errors.Is(err, domain.ErrMemberLicense) {
		t.Fatal(err)
	}
	q.members["limit"] = 4.0
	if err := c.admitInvitations(ctx, "w", planned); !errors.Is(err, domain.ErrSeatLimit) {
		t.Fatal(err)
	}
	inv.Joined = true
	if _, err := c.invitationLimit(ctx, inv); !errors.Is(err, domain.ErrInviteFull) {
		t.Fatal(err)
	}
	q.accounts["limit"] = 0.0
	if err := c.admitInvitations(ctx, "w", planned); err != nil {
		t.Fatal(err)
	}
	q.members["used"] = "0"
	if err := c.CheckInvitationQuota(ctx, "w"); !errors.Is(err, domain.ErrUnavailable) {
		t.Fatal(err)
	}
}
