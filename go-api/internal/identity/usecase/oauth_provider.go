package usecase

import (
	"context"
	"crypto/subtle"
	"slices"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

type ProviderGrant struct {
	Type                            string
	Code, Secret, Redirect, Refresh *string
}

func invalidGrant(message string) error { return domain.Reject(400, "bad_request", message) }

func (c *Console) DescribeProvider(ctx context.Context, client, redirect string) (domain.ProviderApplication, error) {
	app, err := c.Accounts.ProviderApplication(ctx, client)
	if err != nil {
		return domain.ProviderApplication{}, err
	}
	if !slices.Contains(app.Redirects, redirect) {
		return domain.ProviderApplication{}, invalidGrant("redirect_uri is invalid")
	}
	return app, nil
}

func (c *Console) AuthorizeProvider(ctx context.Context, client, account string) (string, error) {
	app, err := c.Accounts.ProviderApplication(ctx, client)
	if err != nil {
		return "", err
	}
	return c.Sessions.IssueProviderCode(ctx, app.ClientID, account)
}

func (c *Console) ExchangeProviderGrant(ctx context.Context, client string, grant ProviderGrant) (domain.ProviderTokens, error) {
	var zero domain.ProviderTokens
	app, err := c.Accounts.ProviderApplication(ctx, client)
	if err != nil {
		return zero, err
	}
	switch grant.Type {
	case "authorization_code":
		if grant.Code == nil || *grant.Code == "" {
			return zero, invalidGrant("code is required")
		}
		if grant.Secret == nil || subtle.ConstantTimeCompare([]byte(app.Secret), []byte(*grant.Secret)) != 1 {
			return zero, invalidGrant("client_secret is invalid")
		}
		if grant.Redirect == nil || !slices.Contains(app.Redirects, *grant.Redirect) {
			return zero, invalidGrant("redirect_uri is invalid")
		}
		return c.Sessions.ExchangeProviderCode(ctx, app.ClientID, *grant.Code)
	case "refresh_token":
		if grant.Refresh == nil || *grant.Refresh == "" {
			return zero, invalidGrant("refresh_token is required")
		}
		return c.Sessions.RefreshProviderAccess(ctx, app.ClientID, *grant.Refresh)
	default:
		return zero, invalidGrant("invalid grant_type")
	}
}

func (c *Console) ProviderAccount(ctx context.Context, client, token string) (domain.ProviderAccount, error) {
	var zero domain.ProviderAccount
	app, err := c.Accounts.ProviderApplication(ctx, client)
	if err != nil {
		return zero, err
	}
	if token == "" {
		return zero, domain.Reject(401, "unauthorized", "access_token is required")
	}
	id, err := c.Sessions.ResolveProviderAccess(ctx, app.ClientID, token)
	if err != nil {
		return zero, err
	}
	account, err := c.Accounts.ProviderAccount(ctx, id)
	if err != nil {
		return zero, err
	}
	switch account.Status {
	case "active":
		return account, nil
	case "banned":
		return zero, domain.Reject(401, "unauthorized", "Account is banned.")
	default:
		return zero, domain.Reject(401, "unauthorized", "Account is not active.")
	}
}
