package usecase

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

const transferType = "owner_transfer"
const transferFailures = "owner_transfer_error_rate_limit"

func emailCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n), nil
}

func profileLanguage(p domain.AccountProfile) string {
	if p.Language != nil && *p.Language != "" {
		return *p.Language
	}
	return "en-US"
}

func (c *Console) transferOwner(ctx context.Context, sc domain.ConsoleSubject) (domain.AccountProfile, error) {
	var empty domain.AccountProfile
	if c.Config.BillingEnabled {
		plan, err := c.SaaS.Subscription(ctx, sc.ID, false)
		if err != nil {
			return empty, err
		}
		if plan.Plan == "sandbox" || plan.Plan == "" {
			return empty, domain.Reject(403, "forbidden", "Your current plan does not allow workspace ownership transfer")
		}
	}
	if c.Config.EnterpriseEnabled {
		policy, err := c.Enterprise.WorkspacePolicy(ctx, sc.ID)
		if err != nil {
			return empty, err
		}
		if !policy.AllowTransfer {
			return empty, domain.Reject(403, "forbidden", "Workspace policy prohibits ownership transfer")
		}
	}
	if sc.Role != "owner" {
		return empty, domain.ErrOwnerRequired
	}
	return c.Accounts.Profile(ctx, sc.AccountID)
}

func (c *Console) SendOwnerCode(ctx context.Context, sc domain.ConsoleSubject, ip, language string) (string, error) {
	owner, err := c.transferOwner(ctx, sc)
	if err != nil {
		return "", err
	}
	limited, err := c.Sessions.EmailIPLimited(ctx, ip, c.Config.EmailIPLimit)
	if err != nil {
		return "", err
	}
	if limited {
		return "", domain.ErrSendIP
	}
	delay, err := c.Sessions.ReserveEmail(ctx, "owner_transfer_rate_limit", owner.Email, 1, time.Minute)
	if err != nil {
		return "", err
	}
	if delay != 0 {
		return "", domain.ErrTransferRate
	}
	code, err := emailCode()
	if err != nil {
		return "", err
	}
	token := domain.EmailToken{Token: uuid.NewString(), Account: &owner.ID, Email: owner.Email, Code: code, Type: transferType, Workspace: sc.ID}
	var mail *domain.AccountMail
	if c.Config.MailConfigured {
		brand, err := c.mailBrand(ctx)
		if err != nil {
			return "", err
		}
		if language == "" {
			language = profileLanguage(owner)
		}
		m, err := brand.message("owner_transfer_confirm", language, c.Config.EmailLocales, owner.Email, map[string]string{"code": code, "WorkspaceName": sc.Name})
		if err != nil {
			return "", err
		}
		m.TokenType, m.Token = token.Type, token.Token
		mail = &m
	}
	if err = c.Sessions.CreateEmailToken(ctx, token, c.Config.TransferTTL, mail); err != nil {
		return "", err
	}
	return token.Token, nil
}

func (c *Console) ownerProof(ctx context.Context, sc domain.ConsoleSubject, email, token string, verified bool) (domain.EmailToken, error) {
	t, err := c.Sessions.ReadEmailToken(ctx, transferType, token)
	if err != nil {
		return domain.EmailToken{}, err
	}
	if t.Email != email {
		return domain.EmailToken{}, domain.ErrEmailMismatch
	}
	if t.Code == "" || verified != (t.Account == nil) || t.Account != nil && *t.Account != sc.AccountID ||
		t.Workspace != "" && t.Workspace != sc.ID || t.Subject != "" && t.Subject != sc.AccountID {
		return domain.EmailToken{}, domain.ErrInvite
	}
	return t, nil
}

func (c *Console) VerifyOwnerCode(ctx context.Context, sc domain.ConsoleSubject, token, code string) (string, string, error) {
	owner, err := c.transferOwner(ctx, sc)
	if err != nil {
		return "", "", err
	}
	n, err := c.Sessions.EmailFailures(ctx, transferFailures, owner.Email)
	if err != nil {
		return "", "", err
	}
	if n > 5 {
		return "", "", domain.ErrTransferLocked
	}
	current, err := c.ownerProof(ctx, sc, owner.Email, token, false)
	if err != nil {
		return "", "", err
	}
	if subtle.ConstantTimeCompare([]byte(current.Code), []byte(code)) != 1 {
		if err = c.Sessions.RecordEmailFailure(ctx, transferFailures, owner.Email, c.Config.TransferLockout); err != nil {
			return "", "", err
		}
		return "", "", domain.ErrEmailCode
	}
	next := domain.EmailToken{Token: uuid.NewString(), Subject: owner.ID, Email: owner.Email, Code: code, Type: transferType, Workspace: sc.ID}
	if err = c.Sessions.ExchangeEmailToken(ctx, current, &next, c.Config.TransferTTL, transferFailures); err != nil {
		return "", "", err
	}
	return owner.Email, next.Token, nil
}

func (c *Console) TransferOwner(ctx context.Context, sc domain.ConsoleSubject, id, token string) error {
	owner, err := c.transferOwner(ctx, sc)
	if err != nil {
		return err
	}
	account, err := uuid.Parse(id)
	if err != nil {
		return domain.ErrMemberMissing
	}
	if owner.ID == account.String() {
		return domain.ErrOwnerSelf
	}
	proof, err := c.ownerProof(ctx, sc, owner.Email, token, true)
	if err != nil {
		return err
	}
	if err = c.Sessions.ExchangeEmailToken(ctx, proof, nil, 0, ""); err != nil {
		return err
	}
	next, err := c.Accounts.Profile(ctx, account.String())
	if errors.Is(err, domain.ErrSession) {
		return domain.ErrMemberMissing
	}
	if err != nil {
		return err
	}
	if err = c.ChangeMemberRole(ctx, sc, next.ID, "owner"); err != nil {
		if errors.Is(err, domain.ErrMemberDenied) {
			return domain.ErrOwnerRequired
		}
		if errors.Is(err, domain.ErrMemberMissing) {
			return domain.ErrOwnerNotMember
		}
		return err
	}
	if !c.Config.MailConfigured {
		return nil
	}
	brand, err := c.mailBrand(ctx)
	if err != nil {
		return err
	}
	notify := func(recipient domain.AccountProfile, kind string) error {
		msg, err := brand.message(kind, profileLanguage(recipient), c.Config.EmailLocales, recipient.Email, map[string]string{"WorkspaceName": sc.Name, "NewOwnerEmail": next.Email})
		if err != nil {
			return err
		}
		return c.Sessions.QueueAccountMail(ctx, msg, 24*time.Hour)
	}
	return errors.Join(notify(next, "owner_transfer_new_notify"), notify(owner, "owner_transfer_old_notify"))
}
