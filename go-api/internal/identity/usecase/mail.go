package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) RunAccountMail(ctx context.Context, logger *slog.Logger) error {
	for ctx.Err() == nil {
		item, ok, err := c.Sessions.ClaimAccountMail(ctx)
		if err != nil || !ok {
			if err != nil && ctx.Err() == nil {
				logger.Error("account mail claim failed")
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
			continue
		}
		work, cancel := context.WithTimeout(ctx, 40*time.Second)
		err = c.deliverAccountMail(work, item)
		cancel()
		var retry time.Duration
		if err != nil {
			if item.Attempts < 3 {
				retry = 5 * time.Second << item.Attempts
			}
			logger.Warn("account mail delivery failed", "retry", retry != 0)
		}
		done, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		if c.Sessions.SettleAccountMail(done, item, retry) != nil {
			logger.Error("account mail settlement failed")
		}
		cancel()
	}
	return ctx.Err()
}

func (c *Console) deliverAccountMail(ctx context.Context, item domain.AccountMail) error {
	if item.Token != "" {
		t, err := c.Sessions.ReadEmailToken(ctx, item.TokenType, item.Token)
		if errors.Is(err, domain.ErrInvite) || err == nil && t.Email != item.To {
			return nil
		}
		if err != nil {
			return err
		}
	}
	if item.Invitation != "" {
		invitation, err := c.Invitation(ctx, domain.InviteLookup{Token: item.Invitation, Email: item.To})
		if errors.Is(err, domain.ErrInvite) || err == nil && invitation.MembershipUsed {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return c.Mail.Send(ctx, item.ID, item.To, item.Subject, item.HTML)
}
