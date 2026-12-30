package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

const registrationType = "email_register"

func (c *Console) RequireRegistration(ctx context.Context) error {
	allowed, err := c.registrationAllowed(ctx)
	if err != nil {
		return err
	}
	if !allowed {
		return domain.Reject(403, "forbidden", "Forbidden")
	}
	return nil
}

func (c *Console) SendRegistrationCode(ctx context.Context, email, language, ip string) (string, error) {
	if err := c.limitMailIP(ctx, ip); err != nil {
		return "", err
	}
	if err := c.checkEmailFreeze(ctx, email); err != nil {
		return "", err
	}
	account, err := c.Accounts.EmailAccount(ctx, email)
	if err != nil {
		return "", err
	}
	t := domain.EmailToken{Type: registrationType, Email: strings.ToLower(email)}
	kind := "email_register"
	var values map[string]string
	if account.ID != "" {
		// Preserve the public success response without mailing a usable
		// registration code for an existing account or any of its aliases.
		t.Email = account.Email
		kind = "email_register_when_account_exist"
		base := strings.TrimRight(c.Config.ConsoleWebURL, "/")
		values = map[string]string{"account_name": account.Name, "login_url": base + "/signin", "reset_password_url": base + "/reset-password"}
	}
	delay, err := c.Sessions.ReserveEmail(ctx, "email_register_rate_limit", t.Email, 1, time.Minute)
	if err != nil {
		return "", err
	}
	if delay != 0 {
		return "", domain.ErrRegisterRate
	}
	return c.issueEmailCode(ctx, t, kind, language, c.Config.RegisterTTL, values)
}
