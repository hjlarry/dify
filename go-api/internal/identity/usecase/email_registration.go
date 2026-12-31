package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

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

func (c *Console) RegisterEmail(ctx context.Context, token, password, confirm, language, zone, ip string) (Tokens, error) {
	if password != confirm {
		return Tokens{}, domain.ErrPasswordMismatch
	}
	proof, err := c.Sessions.ReadEmailToken(ctx, registrationType, token)
	if err != nil {
		return Tokens{}, proofError(err)
	}
	if proof.Phase != "register" {
		return Tokens{}, domain.ErrEmailToken
	}
	claim, err := c.Sessions.ClaimRegistration(ctx, proof)
	if err != nil {
		return Tokens{}, proofError(err)
	}
	account, err := c.registerVerifiedEmail(ctx, proof.Email, password, language, zone, ip)
	if errors.Is(err, domain.ErrCommitUncertain) {
		return Tokens{}, err
	}
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	consume := err == nil || errors.Is(err, domain.ErrEmailInUse)
	if finish := c.Sessions.SettleRegistration(settle, proof, claim, consume); finish != nil {
		return Tokens{}, proofError(finish)
	}
	if err != nil {
		return Tokens{}, err
	}
	tokens, err := c.issue(ctx, account.ID, "")
	if err != nil {
		return Tokens{}, err
	}
	return tokens, c.Sessions.Reset(ctx, account.Email)
}

func (c *Console) registerVerifiedEmail(ctx context.Context, email, password, language, zone, ip string) (domain.Registration, error) {
	var in domain.Registration
	existing, err := c.Accounts.EmailAccount(ctx, email)
	if err != nil {
		return in, err
	}
	if existing.ID != "" {
		return in, domain.ErrEmailInUse
	}
	if err = c.checkEmailFreeze(ctx, email); err != nil {
		return in, err
	}
	return c.createLoginAccount(ctx, email, password, language, zone, ip, c.Config.Edition == "CLOUD")
}

func (c *Console) createLoginAccount(ctx context.Context, email, password, language, zone, ip string, deferWorkspace bool) (domain.Registration, error) {
	var in domain.Registration
	if err := c.accountCapacity(ctx, 1, domain.ErrSeatLimit); err != nil {
		return in, err
	}
	var err error
	language, defaultZone := domain.LanguageZone(language)
	if zone == "" {
		zone = defaultZone
	}
	email = strings.ToLower(email)
	in = domain.Registration{ID: uuid.NewString(), Name: email, Email: email, Language: language, Zone: zone, IP: ip, Status: "active"}
	if password != "" {
		if in.Digest, in.Salt, err = c.newPassword(password); err != nil {
			return in, err
		}
	}
	if deferWorkspace {
		in.Status = "uninitialized"
		return in, c.Accounts.RegisterAccount(ctx, in)
	}
	err = c.withOwnerWorkspace(ctx, in.ID, in.Name+"'s Workspace", func(ctx context.Context, workspace domain.OwnerWorkspace) error {
		in.Workspace = &workspace
		return c.Accounts.RegisterAccount(ctx, in)
	})
	if err == nil && c.Config.EnterpriseEnabled {
		if joinErr := c.Enterprise.JoinDefaultWorkspace(ctx, in.ID); joinErr != nil {
			slog.WarnContext(ctx, "Could not join enterprise default workspace after registration")
		}
	}
	return in, err
}

// CreateTenant registers an initialized account without issuing a session.
// An Enterprise default membership takes precedence over a new workspace.
func (c *Console) CreateTenant(ctx context.Context, email, name, language, password string) error {
	if err := c.RequireRegistration(ctx); err != nil {
		return err
	}
	if !domain.ValidPassword(password) {
		return domain.ErrInvalidPassword
	}
	if err := c.accountCapacity(ctx, 1, domain.ErrSeatLimit); err != nil {
		return err
	}
	if err := c.checkEmailFreeze(ctx, email); err != nil {
		return err
	}
	local, _, _ := strings.Cut(email, "@")
	if name == "" {
		name = local + "'s Workspace"
	}
	language, zone := domain.LanguageZone(language)
	digest, salt, err := c.newPassword(password)
	if err != nil {
		return err
	}
	in := domain.Registration{ID: uuid.NewString(), Name: local, Email: email, Language: language, Zone: zone, Initialized: true, Status: "active", Digest: digest, Salt: salt}
	if !c.Config.EnterpriseEnabled {
		return c.withOwnerWorkspace(ctx, in.ID, name, func(ctx context.Context, w domain.OwnerWorkspace) error {
			in.Workspace = &w
			return c.Accounts.RegisterAccount(ctx, in)
		})
	}
	// The Enterprise service resolves the account from its committed ID.
	if err = c.Accounts.RegisterAccount(ctx, in); err != nil {
		return err
	}
	if err = c.Enterprise.JoinDefaultWorkspace(ctx, in.ID); err != nil {
		slog.WarnContext(ctx, "Could not join enterprise default workspace after registration")
	}
	ids, err := c.Accounts.MembershipIDs(ctx, in.ID)
	if err == nil && len(ids) == 0 {
		_, err = c.ActivateWorkspace(ctx, in.ID, name)
	}
	if err != nil {
		return errors.Join(errors.New("account created, workspace provisioning failed"), err)
	}
	return nil
}
