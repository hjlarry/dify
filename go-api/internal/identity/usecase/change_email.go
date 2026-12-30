package usecase

import (
	"context"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) CheckEmailAvailable(ctx context.Context, id, email string) error {
	email = strings.ToLower(email)
	if err := c.checkEmailFreeze(ctx, email); err != nil {
		return err
	}
	used, err := c.Accounts.EmailInUse(ctx, id, email)
	if err != nil {
		return err
	}
	if used {
		return domain.ErrEmailInUse
	}
	return nil
}
