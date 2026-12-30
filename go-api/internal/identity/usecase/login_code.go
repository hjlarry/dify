package usecase

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) verifySignIn(ctx context.Context, token, ip string, verify bool) error {
	if c.Config.Edition != "CLOUD" {
		return nil
	}
	action := "signin_code"
	if verify {
		if !c.Config.TurnstileVerifyRequired && token == "" {
			return nil
		}
		action = "signin_code_verify"
	}
	if c.Human == nil {
		return domain.ErrVerificationUnavailable
	}
	return c.Human.Verify(ctx, token, ip, action)
}
