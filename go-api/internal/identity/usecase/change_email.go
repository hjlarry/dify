package usecase

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) CheckEmailAvailable(ctx context.Context, id, email string) error {
	email = strings.ToLower(email)
	if err := c.checkEmailFreeze(ctx, email); err != nil {
		return err
	}
	used, err := c.Accounts.EmailInUse(ctx, id, email)
	if err != nil {
		return err
	}
	if used {
		return domain.ErrEmailInUse
	}
	return nil
}

const (
	changeType     = "change_email"
	changeFailures = "change_email_error_rate_limit"
)

func (c *Console) changeProof(ctx context.Context, account, token string) (domain.EmailToken, error) {
	t, err := c.Sessions.ReadEmailToken(ctx, changeType, token)
	if err != nil {
		return t, proofError(err)
	}
	if t.Account == nil || *t.Account != account {
		return t, domain.ErrEmailToken
	}
	return t, nil
}

func (c *Console) SendChangeEmail(ctx context.Context, account, email, language, phase, token, ip string) (string, error) {
	if err := c.limitMailIP(ctx, ip); err != nil {
		return "", err
	}
	p, err := c.Accounts.Profile(ctx, account)
	if err != nil {
		return "", err
	}
	t := domain.EmailToken{Type: changeType, Email: p.Email, OldEmail: p.Email, Account: &account, ChangePhase: "old_email"}
	kind := "change_email_old"
	if phase == "new_email" {
		proof, err := c.changeProof(ctx, account, token)
		if err != nil {
			return "", err
		}
		if proof.ChangePhase != "old_email_verified" {
			return "", domain.ErrEmailToken
		}
		if !strings.EqualFold(proof.Email, p.Email) {
			return "", domain.ErrEmailMismatch
		}
		t.Email, t.OldEmail, t.ChangePhase, t.Predecessor = strings.ToLower(email), proof.Email, phase, &proof
		kind = "change_email_new"
	} else if !strings.EqualFold(email, p.Email) {
		return "", domain.ErrEmailMismatch
	}
	delay, err := c.Sessions.ReserveEmail(ctx, "change_email_rate_limit", t.Email, 1, time.Minute)
	if err != nil {
		return "", err
	}
	if delay > 0 {
		return "", domain.ErrChangeRate
	}
	if language == "" {
		language = profileLanguage(p)
	}
	next, err := c.issueEmailCode(ctx, t, kind, language, c.Config.ChangeEmailTTL, nil)
	return next, proofError(err)
}

func (c *Console) VerifyChangeEmail(ctx context.Context, account, email, token, code string) (string, error) {
	email = strings.ToLower(email)
	failures, err := c.Sessions.EmailFailures(ctx, changeFailures, email)
	if err != nil {
		return "", err
	}
	if failures > 5 {
		return "", domain.ErrChangeLimited
	}
	proof, err := c.changeProof(ctx, account, token)
	if err != nil {
		return "", err
	}
	if err = c.matchEmailCode(ctx, proof, code, email, changeFailures, c.Config.ChangeEmailLockout); err != nil {
		return "", err
	}
	if proof.ChangePhase != "old_email" && proof.ChangePhase != "new_email" {
		return "", domain.ErrEmailToken
	}
	next := proof
	next.Token = uuid.NewString()
	next.ChangePhase += "_verified"
	if err = c.Sessions.ExchangeEmailToken(ctx, proof, &next, c.Config.ChangeEmailTTL, changeFailures); err != nil {
		return "", proofError(err)
	}
	return next.Token, nil
}

func (c *Console) ResetEmail(ctx context.Context, sc domain.ConsoleSubject, email, token string) (domain.AccountProfile, error) {
	var p domain.AccountProfile
	email = strings.ToLower(email)
	if err := c.checkEmailFreeze(ctx, email); err != nil {
		return p, err
	}
	proof, err := c.changeProof(ctx, sc.AccountID, token)
	if err != nil {
		return p, err
	}
	if proof.ChangePhase != "new_email_verified" || strings.ToLower(proof.Email) != email {
		return p, domain.ErrEmailToken
	}
	if err = c.Accounts.ResetEmail(ctx, sc.AccountID, proof.OldEmail, email); err != nil {
		return p, err
	}
	// A newly issued challenge can supersede this proof after the database commit.
	if err = c.Sessions.ExchangeEmailToken(ctx, proof, nil, 0, ""); err != nil && !errors.Is(err, domain.ErrInvite) {
		return p, err
	}
	p, err = c.ReadProfile(ctx, sc, false)
	if err != nil || c.Mail == nil {
		return p, err
	}
	brand, err := c.mailBrand(ctx)
	if err != nil {
		return p, err
	}
	msg, err := brand.message("change_email_completed", profileLanguage(p), c.Config.EmailLocales, email, map[string]string{"email": email})
	if err != nil {
		return p, err
	}
	return p, c.Sessions.QueueAccountMail(ctx, msg, 24*time.Hour)
}
