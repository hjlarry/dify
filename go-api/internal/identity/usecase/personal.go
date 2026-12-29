package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func (c *Console) PersonalGrant(ctx context.Context, secret string) (domain.PersonalGrant, error) {
	id := crypto.PersonalID(secret)
	if id == "" {
		return domain.PersonalGrant{}, domain.ErrPersonalInvalid
	}
	if c.Config.SecretKey == "" {
		return domain.PersonalGrant{}, domain.ErrUnavailable
	}
	return c.Accounts.AuthenticatePersonal(ctx, id, func(owner, digest string) bool {
		return crypto.VerifyPersonal(c.Config.SecretKey, id, owner, secret, digest)
	})
}
