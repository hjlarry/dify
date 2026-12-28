package commercial

import "context"

// TenantEntitlements represents workspace plan and feature limits resolved from dify-saas.
type TenantEntitlements struct {
	Plan           string
	BillingEnabled bool
	FeatureFlags   map[string]bool
	Limits         map[string]int64
}

// QuotaCheckResult represents a quota admission decision from dify-saas.
type QuotaCheckResult struct {
	Allowed        bool
	DenyCode       string
	DenyMessage    string
	RemainingUnits int64
	ReservationID  string
}

// UsageReport represents post-execution usage committed back to dify-saas.
type UsageReport struct {
	TenantID         string
	AppID            string
	RunID            string
	ReservationID    string
	Resource         string
	PromptTokens     int64
	CompletionTokens int64
	Provider         string
	Model            string
}

// SaaSPort isolates dify-saas billing/quota/entitlement calls behind a DDD outbound port.
//
// Two-phase transport strategy (zero domain/usecase changes across phases):
//   - Phase 1 (Zero changes to dify-saas): HTTP adapter speaking the existing Go-Kratos
//     BILLING_API_URL contract (Billing-Api-Secret-Key, /v1/subscription/*, /v1/quota/*),
//     or directly consuming dify-saas's existing Kratos gRPC proto if exposed.
//   - Phase 2 (Optional transport cutover): Unified gRPC adapter against proto/dify/v1/commercial.proto.
type SaaSPort interface {
	GetTenantEntitlements(ctx context.Context, tenantID string) (TenantEntitlements, error)
	CheckQuota(ctx context.Context, tenantID, resource string, requestedUnits int64) (QuotaCheckResult, error)
	ReportUsage(ctx context.Context, report UsageReport) error
}

// EnterprisePort isolates dify-enterprise RBAC, app access, and audit calls behind a DDD outbound port.
//
// Two-phase transport strategy (zero domain/usecase changes across phases):
//   - Phase 1 (Zero changes to dify-enterprise): HTTP adapter speaking the existing
//     ENTERPRISE_API_URL /inner/api/* and /inner/api/rbac/* contract
//     (Enterprise-Api-Secret-Key, X-Inner-Tenant-Id, X-Inner-Account-Id).
//   - Phase 2 (Optional transport cutover): Unified gRPC adapter against proto/dify/v1/commercial.proto.
type EnterprisePort interface {
	CheckPermission(ctx context.Context, tenantID, accountID, permissionKey, resourceID string) (bool, error)
	CheckAppAccess(ctx context.Context, tenantID, appID, subjectID, subjectType string) (bool, error)
}

// CommunityPorts provides zero-dependency local allow-all implementations for Community/Self-Hosted edition.
type CommunityPorts struct{}

func NewCommunityPorts() CommunityPorts { return CommunityPorts{} }

func (CommunityPorts) GetTenantEntitlements(_ context.Context, _ string) (TenantEntitlements, error) {
	return TenantEntitlements{
		Plan:           "sandbox",
		BillingEnabled: false,
		FeatureFlags:   map[string]bool{},
		Limits:         map[string]int64{},
	}, nil
}

func (CommunityPorts) CheckQuota(_ context.Context, _, _ string, _ int64) (QuotaCheckResult, error) {
	return QuotaCheckResult{Allowed: true, RemainingUnits: -1}, nil
}

func (CommunityPorts) ReportUsage(_ context.Context, _ UsageReport) error { return nil }

func (CommunityPorts) CheckPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return true, nil
}

func (CommunityPorts) CheckAppAccess(_ context.Context, _, _, _, _ string) (bool, error) {
	return true, nil
}
