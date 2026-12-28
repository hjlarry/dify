package commercial

import (
	"context"
	"testing"
)

func TestCommunityPortsAllowAll(t *testing.T) {
	ctx := context.Background()
	ports := NewCommunityPorts()

	var saas SaaSPort = ports
	var ee EnterprisePort = ports

	ent, err := saas.GetTenantEntitlements(ctx, "tenant-1")
	if err != nil {
		t.Fatalf("GetTenantEntitlements error: %v", err)
	}
	if ent.BillingEnabled {
		t.Fatalf("expected BillingEnabled=false in community mode")
	}

	quota, err := saas.CheckQuota(ctx, "tenant-1", "workflow_run", 1)
	if err != nil || !quota.Allowed {
		t.Fatalf("expected quota allowed in community mode, got %+v err=%v", quota, err)
	}

	if err := saas.ReportUsage(ctx, UsageReport{TenantID: "tenant-1", Resource: "workflow_run"}); err != nil {
		t.Fatalf("ReportUsage error: %v", err)
	}

	allowed, err := ee.CheckPermission(ctx, "tenant-1", "acc-1", "apps:write", "app-1")
	if err != nil || !allowed {
		t.Fatalf("expected permission allowed in community mode, got %v err=%v", allowed, err)
	}

	appAllowed, err := ee.CheckAppAccess(ctx, "tenant-1", "app-1", "user-1", "account")
	if err != nil || !appAllowed {
		t.Fatalf("expected app access allowed in community mode, got %v err=%v", appAllowed, err)
	}
}
