package domain

import (
	"context"
	"errors"
)

var (
	ErrSocialProvider = errors.New("invalid OAuth provider")
	ErrSocialRequest  = errors.New("OAuth process failed")
	ErrSocialDenied   = errors.New("OAuth authorization failed")
)

type SocialIdentity struct {
	ID, Name, Email string
}

// Provider access tokens are used only during this exchange.
type SocialProviders interface {
	AuthorizationURL(provider, state string) (string, error)
	Identity(ctx context.Context, provider, code string) (SocialIdentity, error)
}

var ErrSocialClaim = errors.New("OAuth identity claim unavailable")

type SocialClaim func(ctx context.Context, ensureOwned func() error) error
