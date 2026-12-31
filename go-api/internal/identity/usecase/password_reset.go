package usecase

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

const resetType = "reset_password"
const resetFailures = "forgot_password_error_rate_limit"

func (c *Console) RequireInstalled(ctx context.Context) error {
	installed, err := c.Installed(ctx)
	if err != nil {
		return err
	}
	if !installed {
		return domain.ErrNotSetup
	}
	return nil
}

func (c *Console) registrationAllowed(ctx context.Context) (bool, error) {
	allowed := c.Config.AllowRegister
	if c.Config.EnterpriseEnabled {
		info, err := c.Enterprise.SystemInfo(ctx)
		if err != nil {
			return false, err
		}
		if value, ok := info["IsAllowRegister"]; ok {
			allowed, _ = value.(bool)
		}
	}
	return allowed, nil
}

func (c *Console) limitMailIP(ctx context.Context, ip string) error {
	limited, err := c.Sessions.EmailIPLimited(ctx, ip, c.Config.EmailIPLimit)
	if err != nil {
		return err
	}
	if limited {
		return domain.ErrSendIP
	}
	return nil
}

func (c *Console) issueEmailCode(ctx context.Context, t domain.EmailToken, kind, language string, ttl time.Duration, values map[string]string) (string, error) {
	code, err := emailCode()
	if err != nil {
		return "", err
	}
	t.Code, t.Token = code, uuid.NewString()
	var mail *domain.AccountMail
	if c.Mail != nil && kind != "" {
		brand, err := c.mailBrand(ctx)
		if err != nil {
			return "", err
		}
		if values == nil {
			values = map[string]string{}
		}
		values["code"] = code
		message, err := brand.message(kind, language, c.Config.EmailLocales, t.Email, values)
		if err != nil {
			return "", err
		}
		message.TokenType, message.Token = t.Type, t.Token
		mail = &message
	}
	if t.Type == loginCodeType {
		err = c.Sessions.CreateLoginChallenge(ctx, t, c.Config.LoginCodeAttempts, ttl, mail)
	} else {
		err = c.Sessions.CreateEmailToken(ctx, t, ttl, mail)
	}
	if err != nil {
		return "", err
	}
	return t.Token, nil
}

func (c *Console) SendPasswordReset(ctx context.Context, email, language, ip string, login bool) (string, error) {
	t := domain.EmailToken{Type: resetType, Email: strings.ToLower(email)}
	if login {
		// The login-page sender uses login eligibility checks, including
		// exact-case precedence and account suspension.
		if err := c.checkEmailFreeze(ctx, email); err != nil {
			return "", err
		}
		candidates, err := c.Accounts.Candidates(ctx, email)
		if err != nil {
			return "", err
		}
		if len(candidates) > 0 {
			account := candidates[0]
			if account.Status == "banned" {
				return "", domain.ErrBanned
			}
			t.Account, t.Email = &account.ID, account.Email
		}
	} else {
		if err := c.limitMailIP(ctx, ip); err != nil {
			return "", err
		}
		account, err := c.Accounts.EmailAccount(ctx, email)
		if err != nil {
			return "", err
		}
		if account.ID != "" {
			t.Account, t.Email = &account.ID, account.Email
		}
	}
	register, err := c.registrationAllowed(ctx)
	if err != nil {
		return "", err
	}
	delay, err := c.Sessions.ReserveEmail(ctx, "reset_password_rate_limit", t.Email, 1, time.Minute)
	if err != nil {
		return "", err
	}
	if delay != 0 {
		return "", domain.ErrResetRate
	}
	kind := "reset_password"
	if t.Account == nil {
		kind = "reset_password_when_account_not_exist"
		if !register {
			kind += "_no_register"
		}
	}
	return c.issueEmailCode(ctx, t, kind, language, c.Config.ResetTTL, map[string]string{"sign_up_url": strings.TrimRight(c.Config.ConsoleWebURL, "/") + "/signup"})
}

func proofError(err error) error {
	if errors.Is(err, domain.ErrInvite) {
		return domain.ErrEmailToken
	}
	return err
}

func (c *Console) matchEmailCode(ctx context.Context, proof domain.EmailToken, code, email, bucket string, lockout time.Duration) error {
	if email != strings.ToLower(proof.Email) {
		return domain.ErrEmailMismatch
	}
	if subtle.ConstantTimeCompare([]byte(proof.Code), []byte(code)) != 1 {
		if err := c.Sessions.RecordEmailFailure(ctx, bucket, email, lockout); err != nil {
			return err
		}
		return domain.ErrEmailCode
	}
	return nil
}

func (c *Console) VerifyEmailCode(ctx context.Context, email, token, code string, registration bool) (string, error) {
	kind, phase, bucket := resetType, "reset", resetFailures
	ttl, lockout, limitErr := c.Config.ResetTTL, c.Config.ResetLockout, domain.ErrResetLimited
	if registration {
		kind, phase, bucket = registrationType, "register", "email_register_error_rate_limit"
		ttl, lockout, limitErr = c.Config.RegisterTTL, c.Config.RegisterLockout, domain.ErrRegisterLimited
	}
	email = strings.ToLower(email)
	failures, err := c.Sessions.EmailFailures(ctx, bucket, email)
	if err != nil {
		return "", err
	}
	if failures > 5 {
		return "", limitErr
	}
	proof, err := c.Sessions.ReadEmailToken(ctx, kind, token)
	if err != nil {
		return "", proofError(err)
	}
	if proof.Phase != "" && (!registration || proof.Phase != "register") {
		return "", domain.ErrEmailToken
	}
	if err = c.matchEmailCode(ctx, proof, code, email, bucket, lockout); err != nil {
		return "", err
	}
	next := proof
	next.Token, next.Phase = uuid.NewString(), phase
	if registration {
		next.Email = email
	}
	if err = c.Sessions.ExchangeEmailToken(ctx, proof, &next, ttl, bucket); err != nil {
		return "", proofError(err)
	}
	return next.Token, nil
}

func (c *Console) ResetPassword(ctx context.Context, token, password, confirm string) error {
	if password != confirm {
		return domain.ErrPasswordMismatch
	}
	proof, err := c.Sessions.ReadEmailToken(ctx, resetType, token)
	if err != nil {
		return proofError(err)
	}
	if err = c.Sessions.ExchangeEmailToken(ctx, proof, nil, 0, ""); err != nil {
		return proofError(err)
	}
	if proof.Phase != "reset" {
		return domain.ErrEmailToken
	}
	var id string
	if proof.Account != nil {
		id = *proof.Account
	} else {
		account, err := c.Accounts.EmailAccount(ctx, proof.Email)
		if err != nil {
			return err
		}
		if account.ID == "" || !strings.EqualFold(account.Email, proof.Email) {
			return domain.ErrAccountMissing
		}
		id = account.ID
	}
	digest, salt, err := c.newPassword(password)
	if err != nil {
		return err
	}
	return c.Accounts.ResetAccountPassword(ctx, id, proof.Email, digest, salt)
}

func (c *Console) ResetInnerPassword(ctx context.Context, id, password string) error {
	email, err := c.Accounts.AccountEmailByID(ctx, id)
	if err != nil {
		return err
	}
	return c.ResetManagedPassword(ctx, id, email, password)
}

// ResetManagedPassword uses the original stored address as a write precondition.
func (c *Console) ResetManagedPassword(ctx context.Context, id, email, password string) error {
	if !domain.ValidPassword(password) {
		return domain.ErrInvalidPassword
	}
	digest, salt, err := c.newPassword(password)
	if err != nil {
		return err
	}
	if err = c.Accounts.ResetAccountPassword(ctx, id, email, digest, salt); err != nil {
		return err
	}
	if err = c.Sessions.Reset(ctx, strings.ToLower(email)); err != nil {
		slog.WarnContext(ctx, "could not clear login failures after password reset", "account_id", id)
	}
	return nil
}
