package usecase

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) RevokeOpenSession(ctx context.Context, caller domain.OpenCaller, id string) error {
	self := id == ""
	if self {
		id = caller.Token
	}
	token, err := uuid.Parse(id)
	if err != nil {
		return domain.ErrOpenSession
	}
	digest, err := c.Accounts.RevokeOAuthSession(ctx, caller.Account, token.String())
	if self && errors.Is(err, domain.ErrOpenSession) {
		return nil
	}
	if err == nil && digest != "" {
		return c.Sessions.InvalidateOAuth(ctx, digest)
	}
	return err
}
