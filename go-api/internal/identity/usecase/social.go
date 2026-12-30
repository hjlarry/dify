package usecase

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

type SocialLogin struct {
	Provider, Code, Zone, Language, BrowserLanguage, IP string
	Invite                                              *string
	EndUser                                             bool
}
type SocialResult struct {
	Tokens  Tokens
	NewUser bool
}

func (c *Console) CompleteSocial(ctx context.Context, in SocialLogin) (SocialResult, error) {
	var result SocialResult
	user, err := c.Social.Identity(ctx, in.Provider, in.Code)
	if err != nil {
		return result, err
	}
	if user.ID == "" || strings.TrimSpace(user.Email) == "" {
		return result, domain.ErrSocialDenied
	}
	err = c.Sessions.WithSocialIdentity(ctx, in.Provider, user.ID, user.Email, func(ctx context.Context, owned func() error) error {
		a, err := c.resolveSocial(ctx, in, user)
		if err != nil {
			return err
		}
		result.NewUser = a.ID == ""
		if result.NewUser {
			if err = owned(); err != nil {
				return err
			}
			if a, err = c.registerSocial(ctx, in, user); err != nil {
				return err
			}
		}
		switch a.Status {
		case "active", "uninitialized", "pending":
		case "banned":
			return domain.ErrBanned
		default:
			return domain.ErrAccountMissing
		}
		if err = owned(); err != nil {
			return err
		}
		if err = c.Accounts.LinkSocialAccount(ctx, a, in.Provider, user.ID); err != nil {
			return err
		}
		err = c.Sessions.WithSocialAccount(ctx, a.ID, func(ctx context.Context, accountOwned func() error) error {
			check := func() error {
				if err := owned(); err != nil {
					return err
				}
				return accountOwned()
			}
			if err := check(); err != nil {
				return err
			}
			initialize := a.Status == "pending" && in.Invite == nil
			if !in.EndUser {
				active, err := c.socialWorkspace(ctx, a, result.NewUser, in.Invite != nil, check)
				if err != nil {
					return err
				}
				initialize = initialize || active && a.Status == "uninitialized"
			}
			if err := check(); err != nil {
				return err
			}
			return c.Accounts.CompleteSocialLogin(ctx, a, in.Provider, user.ID, in.IP, initialize)
		})
		if err != nil {
			return err
		}
		if err = owned(); err != nil {
			return err
		}
		result.Tokens, err = c.issue(ctx, a.ID, "")
		return err
	})
	if err != nil {
		return SocialResult{}, err
	}
	return result, nil
}

// A previously linked provider subject survives email changes. An invitation
// is stricter and always targets its original account and email.
func (c *Console) resolveSocial(ctx context.Context, in SocialLogin, user domain.SocialIdentity) (domain.LoginAccount, error) {
	var target string
	email := strings.TrimSpace(user.Email)
	if in.Invite != nil {
		invitation, err := c.Invitation(ctx, domain.InviteLookup{Token: *in.Invite})
		if err != nil {
			return domain.LoginAccount{}, err
		}
		if !strings.EqualFold(strings.TrimSpace(invitation.Email), email) {
			return domain.LoginAccount{}, domain.ErrEmailMismatch
		}
		target, email = invitation.AccountID, invitation.Email
	} else {
		a, err := c.Accounts.SocialAccount(ctx, in.Provider, user.ID)
		if err != nil || a.ID != "" {
			return a, err
		}
	}
	accounts, err := c.Accounts.Candidates(ctx, email)
	if err != nil {
		return domain.LoginAccount{}, err
	}
	for _, a := range accounts {
		if target == "" || target == a.ID {
			return a, nil
		}
	}
	if in.Invite != nil {
		return domain.LoginAccount{}, domain.ErrInvite
	}
	return domain.LoginAccount{}, nil
}

func (c *Console) registerSocial(ctx context.Context, in SocialLogin, user domain.SocialIdentity) (domain.LoginAccount, error) {
	var a domain.LoginAccount
	email := strings.ToLower(strings.TrimSpace(user.Email))
	allowed, err := c.registrationAllowed(ctx)
	if err != nil {
		return a, err
	}
	if allowed {
		if err = c.accountCapacity(ctx, 1, domain.ErrSeatLimit); err != nil {
			return a, err
		}
	}
	if err = c.checkEmailFreeze(ctx, email); err != nil {
		return a, err
	}
	if !allowed {
		return a, domain.ErrLogin
	}
	language := in.Language
	if language == "" {
		language = in.BrowserLanguage
	}
	language, zone := domain.LanguageZone(language)
	if in.Zone != "" {
		zone = in.Zone
	}
	a = domain.LoginAccount{ID: uuid.NewString(), Name: user.Name, Email: email, Status: "active"}
	if a.Name == "" {
		a.Name = "Dify"
	}
	if in.EndUser || c.Config.Edition == "CLOUD" {
		a.Status = "uninitialized"
	}
	return a, c.Accounts.RegisterAccount(ctx, domain.Registration{ID: a.ID, Initialized: a.Status == "active", Name: a.Name, Email: a.Email, Language: language, Zone: zone, Status: a.Status, IP: in.IP})
}

func (c *Console) socialWorkspace(ctx context.Context, a domain.LoginAccount, fresh, invited bool, owned func() error) (bool, error) {
	active, err := c.provisionLoginWorkspace(ctx, a, invited)
	if !fresh || c.Config.Edition == "CLOUD" || !c.Config.EnterpriseEnabled {
		return active, err
	}
	if err != nil && !errors.Is(err, domain.ErrWorkspaceCreationDenied) && !errors.Is(err, domain.ErrWorkspaceLimit) {
		return false, err
	}
	if lost := owned(); lost != nil {
		return false, lost
	}
	if joinErr := c.Enterprise.JoinDefaultWorkspace(ctx, a.ID); joinErr != nil {
		slog.WarnContext(ctx, "default workspace join failed after OAuth registration", "account", a.ID)
	}
	if err != nil {
		joined, checkErr := c.Accounts.HasActiveWorkspace(ctx, a.ID)
		if checkErr != nil || joined {
			return joined, checkErr
		}
	}
	return active, err
}

// PersonalSession gives a direct portal return its own proof with precisely
// the Console login expiry. A PKCE resume must complete on the initiating tab.
func (c *Console) PersonalSession(ctx context.Context, access string) (string, time.Time, error) {
	if !c.Config.WebappAccountLogin {
		return "", time.Time{}, domain.ErrSession
	}
	claims := c.verify(access, passport)
	id, _ := claims["user_id"].(string)
	expires, ok := claims["exp"].(float64)
	if !ok || uuid.Validate(id) != nil || claims["iss"] != c.Config.Edition || claims["token_source"] != nil {
		return "", time.Time{}, domain.ErrSession
	}
	token, err := crypto.IssueHS256JWT(map[string]any{"sub": "Web API Account Login", "token_source": "webapp_account_login", "user_id": id, "auth_type": "internal", "exp": int64(expires)}, c.Config.SecretKey)
	if err != nil {
		return "", time.Time{}, err
	}
	if err = c.Accounts.RecordEndUserHandoff(ctx, id); err != nil {
		return "", time.Time{}, err
	}
	return token, time.Unix(int64(expires), 0).UTC(), nil
}
