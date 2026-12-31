package commercial

import (
	"context"
	"errors"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var ErrMCPIdentity = errors.New("forwarded identity verification failed")

// TenantEntitlements represents workspace plan and feature limits resolved from dify-saas.
type TenantEntitlements struct {
	Plan                string
	BillingEnabled      bool
	FeatureFlags        map[string]bool
	Limits              map[string]int64
	Subscription        map[string]any
	Quotas              map[string]Quota
	DocsProcessing      string
	NextCreditResetDate int64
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
	Bucket           string
	ActualAmount     int64
	Meta             map[string]string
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
	RetentionBilling
	Notifications
	EducationPort
	BillingPortal
	NetworkPolicies
	Plans(ctx context.Context, tenantIDs []string) (map[string]string, error)
	KnowledgeRateLimit(ctx context.Context, tenantID string) (int64, error)
	VectorSpace(ctx context.Context, tenantID string, bypassCache bool) (Quota, error)
	Subscription(ctx context.Context, tenantID string, excludeVectorSpace bool) (TenantEntitlements, error)
	Meters(ctx context.Context, tenantID string) (map[string]Meter, error)
	FreezeType(ctx context.Context, email string) (string, error)
	DeleteAccount(ctx context.Context, account string) error
	AccountDeletionFeedback(ctx context.Context, email, feedback string) error
	Reserve(ctx context.Context, request QuotaRequest) (QuotaCheckResult, error)
	Release(ctx context.Context, report UsageReport) error
	Balance(ctx context.Context, tenantID, bucket string) (Balance, error)
	ConsumeCapped(ctx context.Context, request QuotaRequest) (int64, error)
	GetTenantEntitlements(ctx context.Context, tenantID string) (TenantEntitlements, error)
	CheckQuota(ctx context.Context, tenantID, resource string, requestedUnits int64) (QuotaCheckResult, error)
	ReportUsage(ctx context.Context, report UsageReport) error
}

type ExternalApp struct {
	ID     string `json:"appId"`
	Tenant string `json:"tenantId"`
}

// EnterprisePort isolates dify-enterprise RBAC, app access, and audit calls behind a DDD outbound port.
//
// Two-phase transport strategy (zero domain/usecase changes across phases):
//   - Phase 1 (Zero changes to dify-enterprise): HTTP adapter speaking the existing
//     ENTERPRISE_API_URL /inner/api/* and /inner/api/rbac/* contract
//     (Enterprise-Api-Secret-Key, X-Inner-Tenant-Id, X-Inner-Account-Id).
//   - Phase 2 (Optional transport cutover): Unified gRPC adapter against proto/dify/v1/commercial.proto.
type EnterprisePort interface {
	InitiateDeviceSSO(ctx context.Context, signedState string) (string, error)
	RoleDirectory
	AgentMigrations
	PolicyDirectory
	ResourceAccess
	PolicyBindings
	RoleBindings
	RetainPluginVersion(ctx context.Context, tenant, identifier string) error
	CheckCredentialPolicy(ctx context.Context, id, provider string, kind CredentialType) error
	AppSSOChangedAt(ctx context.Context) (time.Time, error)
	ExternalApps(ctx context.Context, page, limit int, mode, name string) ([]ExternalApp, int, error)
	MemberRoles(ctx context.Context, tenant, actor string, ids []string, language string) (map[string][]MemberRole, error)
	IssueMCPIdentity(context.Context, MCPPrincipal) (string, error)
	VerifyMCPIdentity(ctx context.Context, token, app string) (string, error)
	KnowledgeSpacePermissions(ctx context.Context, tenantID, accountID string, ids []string) (map[string][]SpacePermission, error)
	KnowledgeSpaceBatch(ctx context.Context, tenantID, accountID string, ids []string, query bool) (map[string]bool, error)
	KnowledgeSpaceAccess(ctx context.Context, tenantID, accountID, controlSpaceID string, query bool) (bool, error)
	DatasetWhitelist(ctx context.Context, tenantID, accountID string) (Whitelist, error)
	AgentWhitelist(ctx context.Context, tenantID, accountID string) (Whitelist, error)
	AppWhitelist(ctx context.Context, tenantID, accountID string) (Whitelist, error)
	AppDeletable(ctx context.Context, appID string) (bool, error)
	SystemInfo(ctx context.Context) (map[string]any, error)
	JoinDefaultWorkspace(ctx context.Context, accountID string) error
	WorkspaceInfo(ctx context.Context, tenantID string) (map[string]any, error)
	WorkspacePolicy(context.Context, string) (WorkspacePolicy, error)
	Permissions(ctx context.Context, tenantID, accountID string, resources Resources) (Permissions, error)
	SyncCreator(ctx context.Context, tenantID, accountID, kind, id string) error
	CheckAccess(ctx context.Context, tenantID, accountID, scene, kind, id string) (bool, error)
	CheckPermission(ctx context.Context, tenantID, accountID, permissionKey, resourceID string) (bool, error)
	WebAppAccessMode(ctx context.Context, appID string) (string, error)
	CleanupWebApp(ctx context.Context, appID string) error
	WebAppSubjects(ctx context.Context, appID string) (WebSubjects, error)
	InitializeWebAppAccess(ctx context.Context, appID, mode string) error
	SetWebAppAccess(ctx context.Context, appID string, change WebAccess) error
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

var ErrDeviceSSOURL = errors.New("invalid device SSO redirect URL")

func (CommunityPorts) InitiateDeviceSSO(context.Context, string) (string, error) {
	return "", ErrExternalLogin
}

var ErrExternalLogin = errors.New("external SSO is unavailable")

func (CommunityPorts) AppSSOChangedAt(context.Context) (time.Time, error) {
	return time.Time{}, ErrExternalLogin
}
func (CommunityPorts) ExternalApps(context.Context, int, int, string, string) ([]ExternalApp, int, error) {
	return nil, 0, ErrExternalLogin
}

type MCPPrincipal struct {
	User     string `json:"user_id"`
	Tenant   string `json:"tenant_id"`
	App      string `json:"app_id"`
	Audience string `json:"audience"`
	Role     string `json:"user_type"`
}

func (CommunityPorts) IssueMCPIdentity(context.Context, MCPPrincipal) (string, error) {
	return "", ErrMCPIdentity
}
func (CommunityPorts) VerifyMCPIdentity(context.Context, string, string) (string, error) {
	return "", ErrMCPIdentity
}
func (CommunityPorts) WebAppAccessMode(context.Context, string) (string, error) { return "public", nil }
func (CommunityPorts) CheckAppAccess(_ context.Context, _, _, _, _ string) (bool, error) {
	return true, nil
}

type Quota struct {
	UsageUnknown bool    `json:"usage_unknown,omitempty"`
	Size         float64 `json:"size"`
	Limit        int64   `json:"limit"`
}

type Whitelist struct {
	Unrestricted bool     `json:"unrestricted"`
	IDs          []string `json:"resource_ids"`
}

func (CommunityPorts) DatasetWhitelist(context.Context, string, string) (Whitelist, error) {
	return Whitelist{Unrestricted: true}, nil
}

func (CommunityPorts) AgentWhitelist(context.Context, string, string) (Whitelist, error) {
	return Whitelist{Unrestricted: true}, nil
}
func (CommunityPorts) AppWhitelist(context.Context, string, string) (Whitelist, error) {
	return Whitelist{Unrestricted: true}, nil
}
func (CommunityPorts) AppDeletable(context.Context, string) (bool, error) { return true, nil }

type Resources struct{ App, Dataset, Agent string }
type PermissionSet struct {
	Keys []string `json:"permission_keys"`
}
type Override struct {
	ResourceID string `json:"resource_id"`
	PermissionSet
}
type ResourcePermissions struct {
	Default   []string   `json:"default_permission_keys"`
	Overrides []Override `json:"overrides"`
}
type Permissions struct {
	Workspace PermissionSet       `json:"workspace"`
	App       ResourcePermissions `json:"app"`
	Dataset   ResourcePermissions `json:"dataset"`
	Agent     ResourcePermissions `json:"agent"`
}

func (r ResourcePermissions) For(id string) []string {
	for _, v := range r.Overrides {
		if v.ResourceID == id {
			return v.Keys
		}
	}
	return r.Default
}

func (CommunityPorts) Meters(context.Context, string) (map[string]Meter, error) {
	return map[string]Meter{}, nil
}
func (CommunityPorts) DeleteAccount(context.Context, string) error                   { return nil }
func (CommunityPorts) AccountDeletionFeedback(context.Context, string, string) error { return nil }
func (CommunityPorts) FreezeType(context.Context, string) (string, error)            { return "", nil }
func (CommunityPorts) Reserve(context.Context, QuotaRequest) (QuotaCheckResult, error) {
	return QuotaCheckResult{Allowed: true, RemainingUnits: -1}, nil
}
func (CommunityPorts) Release(context.Context, UsageReport) error { return nil }
func (CommunityPorts) Balance(context.Context, string, string) (Balance, error) {
	return Balance{Quota: -1, Available: -1}, nil
}
func (CommunityPorts) ConsumeCapped(context.Context, QuotaRequest) (int64, error) { return 0, nil }
func (CommunityPorts) JoinDefaultWorkspace(context.Context, string) error         { return nil }
func (CommunityPorts) SystemInfo(context.Context) (map[string]any, error) {
	return map[string]any{}, nil
}
func (CommunityPorts) WorkspaceInfo(context.Context, string) (map[string]any, error) {
	return map[string]any{}, nil
}
func (CommunityPorts) Permissions(context.Context, string, string, Resources) (Permissions, error) {
	return Permissions{}, nil
}
func (CommunityPorts) SyncCreator(context.Context, string, string, string, string) error { return nil }
func (CommunityPorts) CheckAccess(context.Context, string, string, string, string, string) (bool, error) {
	return true, nil
}

func (p CommunityPorts) Subscription(ctx context.Context, tenant string, _ bool) (TenantEntitlements, error) {
	return p.GetTenantEntitlements(ctx, tenant)
}
func (CommunityPorts) Plans(_ context.Context, ids []string) (map[string]string, error) {
	plans := make(map[string]string, len(ids))
	for _, id := range ids {
		plans[id] = "sandbox"
	}
	return plans, nil
}
func (CommunityPorts) KnowledgeRateLimit(context.Context, string) (int64, error) {
	return -1, nil
}
func (CommunityPorts) VectorSpace(context.Context, string, bool) (Quota, error) {
	return Quota{Limit: -1}, nil
}

func (CommunityPorts) KnowledgeSpaceBatch(_ context.Context, _, _ string, ids []string, _ bool) (map[string]bool, error) {
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	return allowed, nil
}

func (CommunityPorts) KnowledgeSpaceAccess(context.Context, string, string, string, bool) (bool, error) {
	return true, nil
}

type MemberRole struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (CommunityPorts) MemberRoles(context.Context, string, string, []string, string) (map[string][]MemberRole, error) {
	return nil, nil
}

// CredentialType uses the numeric values of PluginManagerInner.
type CredentialType int

const (
	ModelCredential CredentialType = 0
	ToolCredential  CredentialType = 1
)

var (
	ErrCredentialDenied = errtext.New("Credentials not available: Please use ENTERPRISE global credentials")
	ErrCredentialCheck  = errors.New("credential policy check unavailable")
)

func (CommunityPorts) RetainPluginVersion(context.Context, string, string) error { return nil }

func (CommunityPorts) CheckCredentialPolicy(context.Context, string, string, CredentialType) error {
	return nil
}
