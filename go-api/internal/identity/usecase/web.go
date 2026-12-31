package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

const webPurpose = "Web API Passport"

func (c *Console) webPolicy(ctx context.Context, app string) (string, error) {
	if c.Config.Edition != "ENTERPRISE" {
		return "public", nil
	}
	mode, err := c.Enterprise.WebAppAccessMode(ctx, app)
	if err != nil {
		return "", domain.ErrWebPolicy
	}
	switch mode {
	case "public", "private", "private_all", "sso_verified":
		return mode, nil
	}
	return "", domain.ErrWebPolicy
}

// AccessMode is a read-only bootstrap operation. Even when authentication is
// disabled, a supplied code or app id has to resolve to a published site.
func (c *Console) AccessMode(ctx context.Context, code, app string) (string, error) {
	if code == "" && app == "" {
		if c.Config.Edition != "ENTERPRISE" {
			return "public", nil
		}
		return "", domain.Reject(400, "invalid_param", "appId or appCode must be provided")
	}
	if code != "" {
		app = ""
	}
	site, err := c.Accounts.WebPublication(ctx, code, app, "")
	if err != nil {
		return "", err
	}
	return c.webPolicy(ctx, site.App)
}

// PassportStatus distinguishes permission to enter a public app from having
// a valid guest passport. It never creates a visitor or authenticates an account.
func (c *Console) PassportStatus(ctx context.Context, code, session, token string, account bool) (public, valid bool, err error) {
	if code == "" {
		return false, false, nil
	}
	if token != "" && !account {
		sub, err := c.AuthenticateWeb(ctx, code, token)
		if err == nil {
			return true, session == "" || session == sub.Session, nil
		}
		var rejection *domain.Rejection
		if !errors.As(err, &rejection) || (rejection.Status != 401 && rejection.Status != 404) {
			return false, false, err
		}
	}
	mode, err := c.AccessMode(ctx, code, "")
	return mode == "public" && !account, false, err
}

func (c *Console) IssueWebPassport(ctx context.Context, code, session string) (string, error) {
	site, err := c.Accounts.WebPublication(ctx, code, "", "")
	if err != nil {
		return "", err
	}
	mode, err := c.webPolicy(ctx, site.App)
	if err != nil {
		return "", err
	}
	if mode != "public" {
		return "", domain.ErrWebLogin
	}
	if c.Config.SecretKey == "" {
		return "", domain.ErrUnavailable
	}
	guest, err := c.Accounts.IssueVisitor(ctx, site.WebApp, session)
	if err != nil {
		return "", err
	}
	return crypto.IssueHS256JWT(map[string]any{
		"iss": guest.App, "sub": webPurpose, "app_id": guest.App, "app_code": guest.Code, "end_user_id": guest.User,
	}, c.Config.SecretKey)
}

func (c *Console) AuthenticateWeb(ctx context.Context, code, token string) (domain.WebSubject, error) {
	var empty domain.WebSubject
	if code == "" {
		if c.Config.Edition == "ENTERPRISE" {
			return empty, domain.Reject(401, "unauthorized", "Please re-login to access the web app.")
		}
		return empty, domain.Reject(401, "unauthorized", "X-App-Code header is missing.")
	}
	reject := func(message string) (domain.WebSubject, error) {
		if c.Config.Edition == "ENTERPRISE" {
			mode, err := c.AccessMode(ctx, code, "")
			if err != nil {
				return empty, err
			}
			if mode != "public" {
				return empty, domain.ErrWebLogin
			}
		}
		return empty, domain.Reject(401, "unauthorized", message)
	}
	if token == "" {
		return reject("App token is missing.")
	}
	if c.Config.SecretKey == "" {
		return empty, domain.ErrUnavailable
	}
	claims, err := crypto.VerifyHS256JWT(token, c.Config.SecretKey, time.Now())
	switch {
	case errors.Is(err, crypto.ErrExpiredJWT):
		return reject("Token has expired.")
	case errors.Is(err, crypto.ErrJWTSignature):
		return reject("Invalid token signature.")
	case err != nil:
		return reject("Invalid token.")
	}
	app, _ := claims["app_id"].(string)
	stored, _ := claims["app_code"].(string)
	user, _ := claims["end_user_id"].(string)
	if stored == "" || uuid.Validate(app) != nil {
		return empty, domain.ErrWebMissing
	}
	if stored != code {
		return reject("Passport belongs to another web app.")
	}
	if user == "" {
		return empty, domain.ErrWebUser
	}
	subject, err := c.Accounts.WebPublication(ctx, code, app, user)
	if err != nil {
		return empty, err
	}
	if claims["sub"] != webPurpose {
		return reject("Invalid Passport purpose.")
	}
	if subject.Linked {
		return reject("Account Passport required.")
	}
	source := claims["token_source"]
	switch source {
	case "webapp_account":
		return reject("Account Passport has no account mapping.")
	case nil, "webapp":
	default:
		return reject("Invalid Passport source.")
	}
	mode, err := c.webPolicy(ctx, subject.App)
	if err != nil {
		return empty, err
	}
	if mode != "public" {
		return empty, domain.ErrWebLogin
	}
	if source == "webapp" {
		return empty, domain.Reject(401, "unauthorized", "webapp token expired.")
	}
	return subject, nil
}
