package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c *Console) limitEducation(ctx context.Context, account, operation string) error {
	p, err := c.Accounts.Profile(ctx, account)
	if errors.Is(err, domain.ErrSession) {
		return domain.ErrAccountMissing
	}
	if err != nil {
		return err
	}
	prefix, code := "edu_verification_rate_limit", "education_verify_limit"
	if operation == "activate" {
		prefix, code = "edu_activation_rate_limit", "education_activate_limit"
	}
	delay, err := c.Sessions.ReserveEmail(ctx, prefix, p.Email, 10, time.Minute)
	if err != nil {
		return err
	}
	if delay > 0 {
		return domain.Reject(429, code, "Rate limit exceeded")
	}
	return nil
}

func (c *Console) VerifyEducation(ctx context.Context, account string) (commercial.EducationEligibility, error) {
	if err := c.limitEducation(ctx, account, "verify"); err != nil {
		return commercial.EducationEligibility{}, err
	}
	return c.SaaS.VerifyEducation(ctx, account)
}

func (c *Console) ActivateEducation(ctx context.Context, sc domain.ConsoleSubject, token, institution, role string) (string, error) {
	if err := c.limitEducation(ctx, sc.AccountID, "activate"); err != nil {
		return "", err
	}
	return c.SaaS.ActivateEducation(ctx, commercial.EducationActivation{Account: sc.AccountID, Tenant: sc.ID, Token: token, Institution: institution, Role: role})
}
