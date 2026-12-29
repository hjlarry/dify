package usecase

import (
	"context"
	"crypto/hmac"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) Invitation(ctx context.Context, lookup domain.InviteLookup) (domain.Invitation, error) {
	i, err := c.Sessions.Invitation(ctx, lookup)
	if err != nil {
		return domain.Invitation{}, err
	}
	return c.Accounts.InvitationDetails(ctx, i)
}

// Invitees may not have a workspace yet. Bind the signed Console identity
// to the invitation without creating or assuming a membership.
func (c *Console) InviteAccount(access, cookie, header string) (string, error) {
	if access == "" {
		return "", nil
	}
	claims := c.verify(access, passport)
	id, _ := claims["user_id"].(string)
	if uuid.Validate(id) != nil || claims["iss"] != c.Config.Edition {
		return "", domain.ErrSession
	}
	if !hmac.Equal([]byte(cookie), []byte(header)) || c.verify(cookie, id) == nil {
		return "", domain.ErrCSRF
	}
	return id, nil
}

func (c *Console) invitationLimit(ctx context.Context, i domain.Invitation) (int64, error) {
	if i.Status == "pending" && i.SetupRequired() {
		if err := c.accountCapacity(ctx, 1, domain.ErrInviteFull); err != nil {
			return 0, err
		}
	}
	if i.Joined {
		return -1, nil
	}
	if i.MembershipUsed {
		return 0, domain.ErrInvite
	}
	if c.Config.BillingEnabled {
		q, err := c.memberQuota(ctx, i.WorkspaceID)
		if err != nil {
			return 0, err
		}
		// Admission for activation counts the live membership rows under lock.
		if q.Limit > 0 {
			return q.Limit, nil
		}
	}
	if c.Config.EnterpriseEnabled {
		return c.workspaceCapacity(ctx, i.WorkspaceID, 1, domain.ErrInviteFull)
	}
	return -1, nil
}

func (c *Console) Activate(ctx context.Context, cmd domain.Activation, actor string) (err error) {
	i, err := c.Invitation(ctx, cmd.InviteLookup)
	if err != nil {
		return err
	}
	if actor != "" && i.AccountID != actor {
		return domain.ErrInviteAccount
	}
	if err = c.checkEmailFreeze(ctx, i.Email); err != nil {
		return err
	}
	if i.SetupRequired() {
		language, ok := domain.SupportedLanguage(cmd.Language)
		if !ok || cmd.Name == "" || utf8.RuneCountInString(cmd.Name) > 30 || cmd.Zone == "" {
			return domain.ErrInvite
		}
		if _, err := time.LoadLocation(cmd.Zone); err != nil {
			return domain.ErrInvite
		}
		cmd.Language = language
	}
	return c.Sessions.WithInvitations(ctx, i.WorkspaceID, func(ctx context.Context) error {
		return c.acceptLink(ctx, i, cmd)
	})
}

func (c *Console) acceptLink(ctx context.Context, i domain.Invitation, cmd domain.Activation) (err error) {
	i, err = c.Sessions.Claim(ctx, i)
	if err != nil {
		return err
	}
	defer func() {
		if errors.Is(err, domain.ErrCommitUncertain) {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if finishErr := c.Sessions.FinishClaim(cleanup, i, err == nil); finishErr != nil {
			err = errors.Join(err, finishErr)
		}
	}()
	limit, err := c.invitationLimit(ctx, i)
	if err != nil {
		return err
	}
	current, err := c.Invitation(ctx, cmd.InviteLookup)
	if err != nil {
		return err
	}
	if current.AccountID != i.AccountID || current.WorkspaceID != i.WorkspaceID || current.SetupRequired() != i.SetupRequired() || current.Role != i.Role {
		return domain.ErrInvite
	}
	if err = c.Accounts.Activate(ctx, current, cmd, limit); err != nil {
		return err
	}
	return c.membershipJoined(ctx, current.WorkspaceID, "", current.AccountID)
}

func (c *Console) checkEmailFreeze(ctx context.Context, email string) error {
	frozen, err := c.SaaS.FreezeType(ctx, strings.ToLower(email))
	if err != nil {
		return err
	}
	if frozen == "email_domain_suspended" {
		return domain.Reject(400, frozen, "This email domain has been suspended.")
	}
	if frozen != "" {
		return domain.Reject(400, "account_in_freeze", "This email account has been deleted within the past 30 days and is temporarily unavailable for new account registration.")
	}
	return nil
}
