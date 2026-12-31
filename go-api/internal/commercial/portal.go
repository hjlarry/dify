package commercial

import (
	"context"
	"errors"
)

type BillingPortal interface {
	ModelProviderPaymentLink(ctx context.Context, provider, tenant, account, email string) (string, error)
	PaymentLink(ctx context.Context, tenant, email, plan, interval string) (string, error)
	Invoices(ctx context.Context, tenant, email string) (string, error)
	ComplianceReport(context.Context, ComplianceRequest) (string, error)
}

type ComplianceRequest struct {
	Name    string `json:"doc_name"`
	Account string `json:"account_id"`
	Tenant  string `json:"tenant_id"`
	IP      string `json:"ip_address"`
	Device  string `json:"device_info"`
}

var (
	ErrBillingBusy        = errors.New("billing request in progress")
	ErrBillingResponse    = errors.New("invalid billing response")
	ErrBillingUnavailable = errors.New("billing service unavailable")
	ErrAnnualDiscount     = errors.New("annual discount active")
	ErrComplianceDocument = errors.New("compliance document not found")
	ErrCompliancePlan     = errors.New("plan excludes compliance document")
)

func (CommunityPorts) ModelProviderPaymentLink(context.Context, string, string, string, string) (string, error) {
	return "", ErrBillingUnavailable
}
func (CommunityPorts) PaymentLink(context.Context, string, string, string, string) (string, error) {
	return "", ErrBillingUnavailable
}
func (CommunityPorts) Invoices(context.Context, string, string) (string, error) {
	return "", ErrBillingUnavailable
}
func (CommunityPorts) ComplianceReport(context.Context, ComplianceRequest) (string, error) {
	return "", ErrBillingUnavailable
}
