package usecase

import (
	"context"
	"errors"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// ModelProviderPaymentLink is the original provider checkout, separate
// from the workspace's subscription plan.
func (c *Console) ModelProviderPaymentLink(ctx context.Context, provider string) (string, error) {
	sc, ok := domain.Console(ctx)
	if !ok {
		return "", domain.ErrSession
	}
	if err := c.CheckMemberManager(ctx, sc, "billing_manage"); err != nil {
		return "", err
	}
	if provider != "anthropic" {
		return "", domain.Reject(400, "invalid_param", "provider name "+provider+" is invalid")
	}
	profile, err := c.Accounts.Profile(ctx, sc.AccountID)
	if err != nil {
		return "", err
	}
	return c.SaaS.ModelProviderPaymentLink(ctx, provider, sc.ID, sc.AccountID, profile.Email)
}

func (c *Console) BillingPortal(ctx context.Context, sc domain.ConsoleSubject, plan, interval string) (string, error) {
	profile, err := c.Accounts.Profile(ctx, sc.AccountID)
	if errors.Is(err, domain.ErrSession) {
		return "", domain.ErrAccountMissing
	}
	if err != nil {
		return "", err
	}
	if plan == "" {
		return c.SaaS.Invoices(ctx, sc.ID, profile.Email)
	}
	return c.SaaS.PaymentLink(ctx, sc.ID, profile.Email, plan, interval)
}

func (c *Console) ComplianceReport(ctx context.Context, sc domain.ConsoleSubject, name, ip, device string) (string, error) {
	req := commercial.ComplianceRequest{Account: sc.AccountID, Tenant: sc.ID, Name: name, IP: ip, Device: device}
	var link string
	err := c.Sessions.WithComplianceLimit(ctx, sc, func() error {
		var err error
		link, err = c.SaaS.ComplianceReport(ctx, req)
		return err
	})
	return link, err
}
