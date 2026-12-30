package usecase

import (
	"context"
	"errors"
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

type CodeLogin struct {
	Email, Code, Token, Turnstile, Language, Zone, IP string
	Invitation                                        *string
	EndUser                                           bool
}

func (c *Console) LoginWithCode(ctx context.Context, in CodeLogin) (Tokens, error) {
	if len(in.Code) != 6 || strings.Trim(in.Code, "0123456789") != "" {
		return Tokens{}, domain.ErrEmailCode
	}
	if err := c.verifySignIn(ctx, in.Turnstile, in.IP, true); err != nil {
		return Tokens{}, err
	}
	normalized := strings.ToLower(in.Email)
	if err := c.Sessions.VerifyLoginChallenge(ctx, normalized, in.Token, in.Code, c.Config.LoginCodeAttempts); err != nil {
		return Tokens{}, err
	}
	if err := c.checkEmailFreeze(ctx, normalized); err != nil {
		return Tokens{}, err
	}
	account, err := c.codeLoginAccount(ctx, in)
	if err != nil {
		return Tokens{}, err
	}
	initialize := false
	if !in.EndUser {
		initialize, err = c.provisionLoginWorkspace(ctx, account, in.Invitation != nil)
		if err != nil {
			return Tokens{}, err
		}
	}
	if err = c.Accounts.CompleteCodeLogin(ctx, account, in.IP, initialize); err != nil {
		return Tokens{}, err
	}
	tokens, err := c.issue(ctx, account.ID, "")
	if err != nil {
		return Tokens{}, err
	}
	return tokens, c.Sessions.Reset(ctx, normalized)
}

func (c *Console) codeLoginAccount(ctx context.Context, in CodeLogin) (domain.LoginAccount, error) {
	var account domain.LoginAccount
	accounts, err := c.Accounts.Candidates(ctx, in.Email)
	if err != nil {
		return account, err
	}
	if len(accounts) > 0 {
		account = accounts[0]
		if account.Status == "banned" {
			return account, domain.ErrBanned
		}
		if account.Status == "closed" {
			return account, domain.ErrAccountMissing
		}
	}
	if in.Invitation != nil {
		i, err := c.Invitation(ctx, domain.InviteLookup{Token: *in.Invitation})
		if err != nil {
			return account, err
		}
		if !strings.EqualFold(i.Email, in.Email) {
			return account, domain.ErrEmailMismatch
		}
		if i.AccountID != account.ID {
			return account, domain.ErrInvite
		}
	}
	if account.ID != "" {
		return account, nil
	}
	allowed, err := c.registrationAllowed(ctx)
	if err != nil {
		return account, err
	}
	if !allowed {
		return account, domain.ErrAccountMissing
	}
	created, err := c.createLoginAccount(ctx, in.Email, "", in.Language, in.Zone, in.IP, in.EndUser || c.Config.Edition == "CLOUD")
	if err != nil {
		return account, err
	}
	return domain.LoginAccount{ID: created.ID, Name: created.Name, Email: created.Email, Status: created.Status}, nil
}

// Invitation sign-in leaves membership acceptance to the invitation route.
// A missing personal workspace is optional for this one login path.
func (c *Console) provisionLoginWorkspace(ctx context.Context, a domain.LoginAccount, invited bool) (bool, error) {
	active, err := c.Accounts.HasActiveWorkspace(ctx, a.ID)
	if err != nil || active {
		return active, err
	}
	const suffix = "'s Workspace"
	name := []rune(a.Name)
	name = name[:min(len(name), 255-len(suffix))]
	err = c.withOwnerWorkspace(ctx, a.ID, string(name)+suffix, func(ctx context.Context, w domain.OwnerWorkspace) error {
		w.LoginEmail = a.Email
		_, err := c.Accounts.ActivateWorkspace(ctx, a.ID, w)
		return err
	})
	if invited && (errors.Is(err, domain.ErrWorkspaceCreationDenied) || errors.Is(err, domain.ErrWorkspaceLimit)) {
		return false, nil
	}
	return err == nil, err
}
