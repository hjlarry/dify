package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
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
	if n := item.Export; n != nil {
		if !n.Expires.After(time.Now()) || c.Config.ConsoleWebURL == "" {
			return nil
		}
		profile, err := c.Accounts.Profile(ctx, n.Account)
		if errors.Is(err, domain.ErrSession) || err == nil && profile.Email == "" {
			return nil
		}
		if err != nil {
			return err
		}
		brand, err := c.mailBrand(ctx)
		if err != nil {
			return err
		}
		message, err := brand.message("log_export_ready", profileLanguage(profile), c.Config.EmailLocales, profile.Email, map[string]string{
			"app_name": n.AppName, "expires_at": n.Expires.UTC().Format("2006-01-02 15:04 UTC"), "download_url": strings.TrimRight(c.Config.ConsoleWebURL, "/") + n.Path,
		})
		if err != nil {
			return err
		}
		return c.Mail.Send(ctx, item.ID, message.To, message.Subject, message.HTML)
	}
	if item.TokenType == loginCodeType {
		active, err := c.Sessions.ActiveLoginChallenge(ctx, item.To, item.Token)
		if err != nil || !active {
			return err
		}
	} else if item.Token != "" {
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
