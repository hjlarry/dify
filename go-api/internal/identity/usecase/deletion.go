package usecase

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

const deletionType = "account_deletion"

var (
	errDeletionRate = domain.Reject(429, "email_code_account_deletion_rate_limit_exceeded", "Too many account deletion emails have been sent. Please try again in 1 minutes.")
	errDeletionCode = domain.Reject(400, "invalid_account_deletion_code", "Invalid account deletion code.")
)

func (c *Console) SendDeletionCode(ctx context.Context, account string) (string, error) {
	p, err := c.Accounts.Profile(ctx, account)
	if errors.Is(err, domain.ErrSession) {
		return "", domain.ErrAccountMissing
	}
	if err != nil {
		return "", err
	}
	delay, err := c.Sessions.ReserveEmail(ctx, "email_code_account_deletion_rate_limit", p.Email, 1, time.Minute)
	if err != nil {
		return "", err
	}
	if delay > 0 {
		return "", errDeletionRate
	}
	t := domain.EmailToken{Type: deletionType, Account: &account, Email: p.Email}
	return c.issueEmailCode(ctx, t, "account_deletion_verification", profileLanguage(p), c.Config.DeletionTTL, nil)
}

func (c *Console) RequestDeletion(ctx context.Context, account, token, code string) error {
	t, err := c.Sessions.ReadEmailToken(ctx, deletionType, token)
	if errors.Is(err, domain.ErrInvite) {
		return errDeletionCode
	}
	if err != nil {
		return err
	}
	if t.Account == nil || *t.Account != account || subtle.ConstantTimeCompare([]byte(t.Code), []byte(code)) != 1 {
		return errDeletionCode
	}
	p, err := c.Accounts.Profile(ctx, account)
	if err != nil {
		return err
	}
	if !strings.EqualFold(t.Email, p.Email) {
		return errDeletionCode
	}
	var ids []string
	if c.Config.Edition == "ENTERPRISE" {
		ids, err = c.Accounts.DeletionMemberships(ctx, account)
		if err != nil {
			return err
		}
	}
	err = c.Sessions.QueueAccountDeletion(ctx, t, ids)
	if errors.Is(err, domain.ErrInvite) {
		return errDeletionCode
	}
	return err
}

func (c *Console) RunAccountDeletion(ctx context.Context, logger *slog.Logger) error {
	return runAccountQueue(ctx, logger, "deletion", c.Sessions.ClaimAccountDeletion, c.performDeletion, c.Sessions.SettleAccountDeletion, func(j domain.AccountDeletion) int { return j.Attempts })
}

// In 1.21.1 Cloud owns the database mutation. Other editions only send
// notifications. Never turn a delayed job for an old email into a deletion.
func (c *Console) performDeletion(ctx context.Context, j domain.AccountDeletion) error {
	p, err := c.Accounts.Profile(ctx, j.Account)
	if errors.Is(err, domain.ErrSession) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(j.Email, p.Email) {
		return nil
	}
	var msg domain.AccountMail
	if c.Mail != nil {
		brand, err := c.mailBrand(ctx)
		if err != nil {
			return err
		}
		msg, err = brand.message("account_deletion_success", profileLanguage(p), c.Config.EmailLocales, p.Email, map[string]string{"email": p.Email})
		if err != nil {
			return err
		}
	}
	if c.Config.Edition == "CLOUD" {
		if err = c.SaaS.DeleteAccount(ctx, j.Account); err != nil {
			return err
		}
	}
	if c.Mail != nil {
		return c.Sessions.QueueAccountMail(ctx, msg, 24*time.Hour)
	}
	return nil
}
