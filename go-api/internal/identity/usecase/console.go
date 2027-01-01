package usecase

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type Console struct {
	ReportInstance      domain.ReportInstance
	FetchClientMetadata domain.ClientMetadataFetcher
	Social              domain.SocialProviders
	LookupRelease       domain.ReleaseLookup
	Human               domain.HumanVerifier
	Config              config.Config
	Accounts            domain.AccountStore
	Engines             domain.EngineStore
	Sessions            domain.Sessions
	Mail                domain.MailSender
	InnerMail           domain.InnerMailSender
	RenderMail          func(context.Context, string, map[string]any) (string, error)
	SaaS                commercial.SaaSPort
	Enterprise          commercial.EnterprisePort
}

type Tokens struct{ Access, Refresh, CSRF string }

func (c *Console) Installed(ctx context.Context) (bool, error) {
	if c.Config.Edition == "CLOUD" {
		return true, nil
	}
	state, err := c.Accounts.Setup(ctx)
	return state.At != nil, err
}

func (c *Console) CheckInit(ctx context.Context, password string) (string, error) {
	if c.Config.Edition == "CLOUD" {
		return "", domain.ErrSetupDone
	}
	state, err := c.Accounts.Setup(ctx)
	if err != nil {
		return "", err
	}
	if state.HasTenants || state.At != nil {
		return "", domain.ErrSetupDone
	}
	if password == "" || !hmac.Equal([]byte(password), []byte(c.Config.InitPassword)) {
		return "", domain.Reject(401, "init_validate_failed", "Init validation failed. Please check the password and try again.")
	}
	if c.Config.SecretKey == "" {
		return "", domain.ErrUnavailable
	}
	return crypto.IssueHS256JWT(map[string]any{"sub": "setup", "exp": time.Now().Add(time.Hour).Unix()}, c.Config.SecretKey)
}

func (c *Console) InitVerified(token string) bool {
	return c.Config.InitPassword == "" || c.verify(token, "setup") != nil
}

func (c *Console) Install(ctx context.Context, name, email, password, language, ip, initToken string) error {
	if c.Config.Edition == "CLOUD" {
		return domain.ErrSetupDone
	}
	if c.Config.SecretKey == "" {
		return domain.ErrUnavailable
	}
	if !c.InitVerified(initToken) {
		state, err := c.Accounts.Setup(ctx)
		if err != nil {
			return err
		}
		if state.HasTenants || state.At != nil {
			return domain.ErrSetupDone
		}
		return domain.ErrInitRequired
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	digest, err := crypto.HashPassword(password, salt, c.Config.PasswordPepper)
	if err != nil {
		return err
	}
	language, zone := domain.LanguageZone(language)
	err = c.Accounts.Install(ctx, domain.Installation{
		AccountID: uuid.NewString(), TenantID: uuid.NewString(), InstanceID: uuid.NewString(),
		Name: name, Email: strings.ToLower(email), Language: language, Zone: zone, IP: ip,
		Digest: digest, Salt: base64.StdEncoding.EncodeToString(salt),
	})
	if err == nil {
		_ = c.reportCommunity(ctx, time.Now().UTC(), true)
	}
	return err
}

func (c *Console) RequirePasswordLogin(ctx context.Context) error {
	return c.requireLoginMethod(ctx, "EnableEmailPasswordLogin", c.Config.PasswordLogin)
}

func (c *Console) RequireCodeLogin(ctx context.Context) error {
	return c.requireLoginMethod(ctx, "EnableEmailCodeLogin", c.Config.CodeLogin)
}

func (c *Console) requireLoginMethod(ctx context.Context, key string, allowed bool) error {
	if c.Config.EnterpriseEnabled {
		info, err := c.Enterprise.SystemInfo(ctx)
		if err != nil {
			return err
		}
		if value, ok := info[key]; ok {
			allowed, _ = value.(bool)
		}
	}
	if !allowed {
		return domain.Reject(403, "forbidden", "Forbidden")
	}
	return nil
}
func (c *Console) Login(ctx context.Context, email, password, ip, inviteToken string, endUser bool) (Tokens, error) {
	if err := c.RequirePasswordLogin(ctx); err != nil {
		return Tokens{}, err
	}
	if c.Config.SecretKey == "" {
		return Tokens{}, domain.ErrUnavailable
	}
	ready, err := c.Installed(ctx)
	if err != nil {
		return Tokens{}, err
	}
	if !ready {
		return Tokens{}, domain.ErrNotSetup
	}
	normalized := strings.ToLower(email)
	if err := c.checkEmailFreeze(ctx, normalized); err != nil {
		return Tokens{}, err
	}
	limited, err := c.Sessions.Limited(ctx, normalized)
	if err != nil {
		return Tokens{}, err
	}
	if limited {
		return Tokens{}, domain.ErrLoginLimit
	}
	var invitation domain.Invitation
	if inviteToken != "" {
		invitation, err = c.Invitation(ctx, domain.InviteLookup{Email: email, Token: inviteToken})
		if err != nil {
			return Tokens{}, err
		}
	}
	candidates, err := c.Accounts.Candidates(ctx, email)
	if err != nil {
		return Tokens{}, err
	}
	for _, a := range candidates {
		if a.Status == "banned" {
			return Tokens{}, domain.ErrBanned
		}
		if a.Status == "closed" {
			continue
		}
		a.Invited = inviteToken != "" && invitation.AccountID == a.ID
		if inviteToken != "" && !a.Invited {
			continue
		}
		if a.Digest == "" {
			if !a.Invited || password == "" {
				continue
			}
			a.Digest, a.Salt, err = c.newPassword(password)
			if err != nil {
				return Tokens{}, err
			}
			a.SetPassword = true
		} else {
			ok, err := crypto.VerifyPassword(password, a.Digest, a.Salt, c.Config.PasswordPepper)
			if err != nil || !ok {
				continue
			}
		}
		if a.Invited && !invitation.Joined {
			if _, err := c.invitationLimit(ctx, invitation); err != nil {
				return Tokens{}, err
			}
		}
		a.AccountOnly = endUser
		if !endUser && (a.Invited || c.Config.Edition == "CLOUD") {
			active, err := c.provisionLoginWorkspace(ctx, a, a.Invited)
			if err != nil {
				return Tokens{}, err
			}
			a.AccountOnly = !active
		}
		if err := c.Accounts.CompleteLogin(ctx, a, ip); err != nil {
			if errors.Is(err, domain.ErrNoWorkspace) && c.Config.EnterpriseEnabled {
				if policyErr := c.checkWorkspaceCreation(ctx); policyErr != nil && !errors.Is(policyErr, domain.ErrWorkspaceCreationDenied) {
					return Tokens{}, policyErr
				}
			}
			return Tokens{}, err
		}
		if err := c.Sessions.Reset(ctx, normalized); err != nil {
			return Tokens{}, err
		}
		return c.issue(ctx, a.ID, "")
	}
	if err = c.Sessions.Failure(ctx, normalized, c.Config.LoginLockout); err != nil {
		return Tokens{}, err
	}
	return Tokens{}, domain.ErrLogin
}

const passport = "Console API Passport"

func (c *Console) issue(ctx context.Context, id, old string) (Tokens, error) {
	var tokens Tokens
	if c.Config.SecretKey == "" || c.Config.AccessTTL <= 0 {
		return tokens, domain.ErrUnavailable
	}
	exp := time.Now().Add(c.Config.AccessTTL).Unix()
	access, err := crypto.IssueHS256JWT(map[string]any{"user_id": id, "iss": c.Config.Edition, "sub": passport, "exp": exp}, c.Config.SecretKey)
	if err != nil {
		return tokens, err
	}
	csrf, err := crypto.IssueHS256JWT(map[string]any{"sub": id, "exp": exp}, c.Config.SecretKey)
	if err != nil {
		return tokens, err
	}
	secret := make([]byte, 64)
	if _, err := rand.Read(secret); err != nil {
		return tokens, err
	}
	refresh := hex.EncodeToString(secret)
	if err = c.Sessions.Save(ctx, id, old, refresh, c.Config.RefreshTTL); err != nil {
		return tokens, err
	}
	return Tokens{Access: access, Refresh: refresh, CSRF: csrf}, nil
}

func (c *Console) Refresh(ctx context.Context, old string, endUser bool) (Tokens, error) {
	id, err := c.Sessions.ResolveRefresh(ctx, old)
	if err != nil {
		return Tokens{}, err
	}
	if uuid.Validate(id) != nil {
		return Tokens{}, domain.ErrRefresh
	}
	if endUser {
		err = c.Accounts.RefreshAccount(ctx, id)
	} else {
		_, err = c.Accounts.Identity(ctx, id)
	}
	if err != nil {
		if errors.Is(err, domain.ErrNoWorkspace) || errors.Is(err, domain.ErrSession) {
			return Tokens{}, domain.ErrRefreshAccount
		}
		return Tokens{}, err
	}
	return c.issue(ctx, id, old)
}

func (c *Console) verify(token, sub string) map[string]any {
	if token == "" || c.Config.SecretKey == "" {
		return nil
	}
	now := time.Now()
	claims, err := crypto.VerifyHS256JWT(token, c.Config.SecretKey, now)
	if err != nil || claims["sub"] != sub {
		return nil
	}
	exp, ok := claims["exp"].(float64)
	if !ok || exp <= float64(now.Unix()) {
		return nil
	}
	return claims
}

func (c *Console) verifiedAccount(access, header, cookie string, csrfRequired bool) (string, error) {
	claims := c.verify(access, passport)
	id, ok := claims["user_id"].(string)
	if !ok || uuid.Validate(id) != nil || claims["iss"] != c.Config.Edition {
		return "", domain.ErrSession
	}
	if csrfRequired && (!hmac.Equal([]byte(header), []byte(cookie)) || c.verify(cookie, id) == nil) {
		return "", domain.ErrCSRF
	}
	return id, nil
}

func (c *Console) Authenticate(ctx context.Context, access, header, cookie string, csrfRequired bool) (domain.ConsoleSubject, error) {
	var empty domain.ConsoleSubject
	id, err := c.verifiedAccount(access, header, cookie, csrfRequired)
	if err != nil {
		return empty, err
	}
	sub, err := c.Accounts.Identity(ctx, id)
	if errors.Is(err, domain.ErrNoWorkspace) || errors.Is(err, domain.ErrBanned) {
		return empty, domain.ErrSession
	}
	return sub, err
}

// The dedicated administrative endpoint uses ADMIN_API_KEY independently
// of console membership. Never accept a user session in place of this key.
func (c *Console) RequireAdmin(ctx context.Context, token string) error {
	if err := c.RequireInstalled(ctx); err != nil {
		return err
	}
	return c.CheckAdminKey(token)
}

// Diagnostics remain accessible with the configured admin key even when the
// installation has no workspace or the database is unavailable.
func (c *Console) CheckAdminKey(token string) error {
	key := c.Config.AdminAPIKey
	if key != "" && token == "" {
		return domain.Reject(401, "unauthorized", "Authorization header is missing.")
	}
	if key == "" || !hmac.Equal([]byte(key), []byte(token)) {
		return domain.Reject(401, "unauthorized", "API key is invalid.")
	}
	return nil
}

func (c *Console) CommunityHeartbeat(ctx context.Context, now time.Time) error {
	return c.reportCommunity(ctx, now.UTC(), false)
}

// Install delivery is best effort. A missing receipt is retried at the
// next eligible heartbeat, without blocking that heartbeat on its success.
func (c *Console) reportCommunity(ctx context.Context, now time.Time, installOnly bool) error {
	if c.ReportInstance == nil || c.Config.Edition != "COMMUNITY" {
		return nil
	}
	s, err := c.Accounts.CommunityInstance(ctx)
	if err != nil || s.ID == "" {
		return err
	}
	if !installOnly && !s.Heartbeat.Before(now.Truncate(24*time.Hour)) {
		return nil
	}
	if !s.Installed && c.ReportInstance(ctx, s, true, now) {
		if err = c.Accounts.RecordInstanceEvent(ctx, s, true, now); err != nil {
			return err
		}
	}
	if !installOnly && c.ReportInstance(ctx, s, false, now) {
		return c.Accounts.RecordInstanceEvent(ctx, s, false, now)
	}
	return nil
}
