package httpclient

import (
	"context"
	"errors"
	"net/url"

	"github.com/langgenius/dify/go-api/internal/commercial"
)

func billingFailure(err error) error {
	var upstream *ServiceError
	if errors.Is(err, errResponse) || errors.As(err, &upstream) && upstream.Status != 408 && upstream.Status != 429 && upstream.Status < 500 {
		return commercial.ErrBillingResponse
	}
	return commercial.ErrBillingUnavailable
}

func (c *billingClient) portal(ctx context.Context, method, path string, q url.Values, body any) (string, error) {
	var out struct {
		URL *string `json:"url"`
	}
	err := c.main.request(ctx, method, path, q, nil, body, &out)
	if err != nil {
		var service *ServiceError
		if errors.As(err, &service) {
			switch path {
			case "/subscription/payment-link":
				if service.Reason == "ANNUAL_DISCOUNT_ACTIVE" {
					return "", commercial.ErrAnnualDiscount
				}
			case "/compliance/download":
				switch service.Reason {
				case "COMPLIANCE_DOCUMENT_NOT_FOUND":
					return "", commercial.ErrComplianceDocument
				case "COMPLIANCE_DOWNLOAD_FORBIDDEN":
					return "", commercial.ErrCompliancePlan
				case "REQUEST_IN_PROGRESS":
					return "", commercial.ErrBillingBusy
				}
			}
		}
		return "", billingFailure(err)
	}
	if out.URL == nil {
		return "", commercial.ErrBillingResponse
	}
	return *out.URL, nil
}

func (c *billingClient) ModelProviderPaymentLink(ctx context.Context, provider, tenant, account, email string) (string, error) {
	return c.portal(ctx, "GET", "/model-provider/payment-link", url.Values{"provider_name": {provider}, "tenant_id": {tenant}, "account_id": {account}, "prefilled_email": {email}}, nil)
}
func (c *billingClient) PaymentLink(ctx context.Context, tenant, email, plan, interval string) (string, error) {
	return c.portal(ctx, "GET", "/subscription/payment-link", url.Values{"plan": {plan}, "interval": {interval}, "prefilled_email": {email}, "tenant_id": {tenant}}, nil)
}
func (c *billingClient) Invoices(ctx context.Context, tenant, email string) (string, error) {
	return c.portal(ctx, "GET", "/invoices", url.Values{"prefilled_email": {email}, "tenant_id": {tenant}}, nil)
}
func (c *billingClient) ComplianceReport(ctx context.Context, request commercial.ComplianceRequest) (string, error) {
	return c.portal(ctx, "POST", "/compliance/download", nil, request)
}
