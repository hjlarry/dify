package usecase

import (
	"context"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) verifySignIn(ctx context.Context, token, ip string, verify bool) error {
	if c.Config.Edition != "CLOUD" {
		return nil
	}
	action := "signin_code"
	if verify {
		if !c.Config.TurnstileVerifyRequired && token == "" {
			return nil
		}
		action = "signin_code_verify"
	}
	if c.Human == nil {
		return domain.ErrVerificationUnavailable
	}
	return c.Human.Verify(ctx, token, ip, action)
}

const loginCodeType = "email_code_login"

func (c *Console) SendLoginCode(ctx context.Context, email, language, turnstile, ip string) (string, error) {
	if err := c.limitMailIP(ctx, ip); err != nil {
		return "", err
	}
	if err := c.verifySignIn(ctx, turnstile, ip, false); err != nil {
		return "", err
	}
	if err := c.checkEmailFreeze(ctx, email); err != nil {
		return "", err
	}
	accounts, err := c.Accounts.Candidates(ctx, email)
	if err != nil {
		return "", err
	}
	normalized := strings.ToLower(email)
	t := domain.EmailToken{Type: loginCodeType, Email: normalized}
	kind := loginCodeType
	if len(accounts) > 0 {
		account := accounts[0]
		if account.Status == "banned" {
			return "", domain.ErrBanned
		}
		t.Account, t.Email = &account.ID, account.Email
	} else {
		allowed, err := c.registrationAllowed(ctx)
		if err != nil {
			return "", err
		}
		// Keep the response indistinguishable for unknown addresses, but never
		// deliver an account creation code while registration is disabled.
		if !allowed {
			kind = ""
		}
	}
	delay, err := c.Sessions.ReserveEmail(ctx, "email_code_login_rate_limit", normalized, 3, 5*time.Minute)
	if err != nil {
		return "", err
	}
	if delay > 0 {
		return "", domain.ErrLoginCodeRate
	}
	if language == "" {
		language = "en-US"
	}
	return c.issueEmailCode(ctx, t, kind, language, c.Config.LoginCodeTTL, nil)
}
