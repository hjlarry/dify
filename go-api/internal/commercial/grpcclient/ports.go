package grpcclient

import "context"

// QuotaCheckResult mirrors dify.commercial.v1.CheckQuotaResponse.
type QuotaCheckResult struct {
	Allowed        bool
	DenyCode       string
	DenyMessage    string
	RemainingUnits int64
}

// UsageReport mirrors dify.commercial.v1.ReportUsageRequest.
type UsageReport struct {
	TenantID         string
	AppID            string
	RunID            string
	Resource         string
	PromptTokens     int64
	CompletionTokens int64
	Provider         string
	Model            string
}

// SaaSPort defines the outbound port to dify-saas over unified Proto/gRPC.
type SaaSPort interface {
	CheckQuota(ctx context.Context, tenantID, resource string, requestedUnits int64) (QuotaCheckResult, error)
	ReportUsage(ctx context.Context, report UsageReport) error
}

// EnterprisePort defines the outbound port to dify-enterprise over unified Proto/gRPC.
type EnterprisePort interface {
	CheckPermission(ctx context.Context, tenantID, accountID, permissionKey, resourceID string) (bool, error)
	CheckAppAccess(ctx context.Context, tenantID, appID, subjectID, subjectType string) (bool, error)
}

// CommunityPorts provides zero-dependency local allow-all implementations for Community/Self-Hosted edition.
type CommunityPorts struct{}

func NewCommunityPorts() CommunityPorts { return CommunityPorts{} }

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
