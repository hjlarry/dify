package usecase

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) RemoveMember(ctx context.Context, sc domain.ConsoleSubject, id string) error {
	member, err := uuid.Parse(id)
	if err != nil {
		return domain.ErrMemberMissing
	}
	if sc.AccountID == member.String() {
		return domain.ErrMemberSelf
	}
	if err = c.manageMembers(ctx, sc, sc.ID); err != nil {
		return err
	}
	return c.Sessions.WithInvitations(ctx, sc.ID, func(ctx context.Context) error {
		return c.removeMember(ctx, sc, member.String(), false)
	})
}

func (c *Console) removeMember(ctx context.Context, sc domain.ConsoleSubject, id string, pending bool) error {
	if sc.AccountID == id {
		return domain.ErrMemberSelf
	}
	m, err := c.Accounts.MemberTarget(ctx, sc.ID, sc.AccountID, id)
	if pending && (errors.Is(err, domain.ErrMemberMissing) || err == nil && m.Status != "pending") {
		return domain.ErrPendingMissing
	}
	if errors.Is(err, domain.ErrMemberMissing) {
		// Post-commit cleanup can be retried for a previously revoked membership.
		// Do not treat unrelated accounts or a different tenant as a successful removal.
		revoked, e := c.Sessions.InvitationsRevoked(ctx, sc.ID, id)
		if e != nil {
			return e
		}
		if !revoked {
			return err
		}
	} else if err != nil {
		return err
	}
	if c.Config.RBACEnabled {
		bound, e := c.Enterprise.BoundRoles(ctx, sc.ID, sc.AccountID, id, "")
		if e != nil {
			return e
		}
		if boundOwner(bound) {
			return domain.ErrMemberRemoveDenied
		}
	}
	if err == nil {
		if err = c.Accounts.RemoveMember(ctx, m, c.Config.RBACEnabled, func(ctx context.Context) error {
			return c.Sessions.ReplaceInvitations(ctx, domain.Invitation{WorkspaceID: m.Tenant, AccountID: m.Member, Email: m.Email}, nil, c.Config.InviteTTL)
		}); err != nil {
			return err
		}
	}
	var syncErr error
	switch c.Config.Edition {
	case "CLOUD":
		syncErr = c.Sessions.InvalidateBilling(ctx, sc.ID)
	case "ENTERPRISE":
		syncErr = c.Sessions.QueueMemberRemoval(ctx, sc.ID, id)
	}
	if c.Config.RBACEnabled {
		syncErr = errors.Join(syncErr, c.Enterprise.DeleteBindings(ctx, sc.ID, id))
	}
	return syncErr
}
