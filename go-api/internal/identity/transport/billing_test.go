package transport_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

const (
	invoicesPath     = "/console/api/billing/invoices"
	subscriptionPath = "/console/api/billing/subscription"
	compliancePath   = "/console/api/compliance/download"
	linkURL          = "https://billing.example.org/portal"
)

type billingPortal struct {
	commercial.CommunityPorts
	tenant, email, plan, interval string
	req                           commercial.ComplianceRequest
	err                           error
	calls                         int
}

func (b *billingPortal) PaymentLink(_ context.Context, tenant, email, plan, interval string) (string, error) {
	b.calls++
	b.tenant, b.email, b.plan, b.interval = tenant, email, plan, interval
	return linkURL, b.err
}
func (b *billingPortal) Invoices(_ context.Context, tenant, email string) (string, error) {
	b.calls++
	b.tenant, b.email = tenant, email
	return linkURL, b.err
}
func (b *billingPortal) ComplianceReport(_ context.Context, in commercial.ComplianceRequest) (string, error) {
	b.calls++
	b.req = in
	return linkURL, b.err
}

type billingAccess struct {
	commercial.CommunityPorts
	scene string
}

func (b billingAccess) CheckAccess(_ context.Context, _, _, scene, kind, id string) (bool, error) {
	return scene == b.scene && kind == "" && id == "", nil
}

func TestBillingPortal(t *testing.T) {
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	b := &billingPortal{}
	f.auth.SaaS = b
	f.expect("GET", subscriptionPath+"?plan=sandbox&interval=month", "", jar, 422)
	f.expect("GET", subscriptionPath+"?plan=team&interval=monthly", "", jar, 422)
	plan := subscriptionPath + "?plan=team&interval=year&tenant_id=fake&prefilled_email=wrong"
	if v := payload(f.expect("GET", plan, "", jar, 200)); v["url"] != linkURL || b.tenant != who["tenant"] || b.email != "alice@example.org" || b.plan != "team" || b.interval != "year" {
		t.Fatal(v, b)
	}
	if v := payload(f.expect("GET", invoicesPath, "", jar, 200)); v["url"] != linkURL || b.calls != 2 {
		t.Fatal(v, b)
	}
	b.err = commercial.ErrAnnualDiscount
	if v := payload(f.expect("GET", plan, "", jar, 409)); v["code"] != "annual_discount_active" {
		t.Fatal(v)
	}
	b.err = nil
	pgtest.Exec(t, f.db, "update tenant_account_joins set role='normal' where account_id=$1", who["account"])
	f.expect("GET", subscriptionPath, "", jar, 403)
	f.expect("GET", invoicesPath, "", jar, 403)
	f.auth.Config.RBACEnabled = true
	f.auth.Enterprise = billingAccess{scene: "billing_manage"}
	f.expect("GET", plan, "", jar, 200)
	f.expect("GET", invoicesPath, "", jar, 403)
	f.auth.Enterprise = billingAccess{scene: "billing_subscription_manage"}
	f.expect("GET", plan, "", jar, 403)
	f.expect("GET", invoicesPath, "", jar, 200)
	if b.calls != 5 {
		t.Fatal(b.calls)
	}
}

func TestComplianceDownload(t *testing.T) {
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	who := payload(f.expect("GET", "/identity", "", jar, 200))
	b := &billingPortal{}
	f.auth.SaaS = b
	f.expect("GET", compliancePath, "", jar, 422)
	const path = compliancePath + "?doc_name=SOC+2"
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{commercial.ErrComplianceDocument, 404, "compliance_document_not_found"},
		{commercial.ErrCompliancePlan, 403, "compliance_download_forbidden"},
		{commercial.ErrBillingBusy, 429, "billing_request_in_progress"},
		{commercial.ErrBillingUnavailable, 503, "billing_unavailable"},
	} {
		b.err = tt.err
		if v := payload(f.expect("GET", path, "", jar, tt.status)); v["code"] != tt.code {
			t.Fatal(v)
		}
	}
	if b.req.Account != who["account"] || b.req.Tenant != who["tenant"] || b.req.Device != "Unknown device" || b.req.Name != "SOC 2" || b.req.IP != "192.0.2.1" {
		t.Fatal(b.req)
	}
	b.err = nil
	f.auth.Config.TrustedProxyCIDRs = "192.0.2.0/24"
	r := httptest.NewRequest("GET", "https://studio.example.org"+path, nil)
	for k, v := range jar {
		r.AddCookie(&http.Cookie{Name: k, Value: v})
	}
	r.Header.Set("X-CSRF-Token", jar[f.auth.Config.CookieName("csrf_token")])
	r.Header.Set("User-Agent", "Test client")
	r.Header.Set("X-Forwarded-For", "203.0.113.1")
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	if w.Code != 200 || b.req.Device != "Test client" || b.req.IP != "203.0.113.1" {
		t.Fatal(w.Code, b.req)
	}
	for range 3 {
		f.expect("GET", path, "", jar, 200)
	}
	if v := payload(f.expect("GET", path, "", jar, 429)); v["code"] != "compliance_rate_limit" || b.calls != 8 {
		t.Fatal(v, b)
	}
}

type countedBilling struct {
	commercial.CommunityPorts
	requests atomic.Int32
}

func (b *countedBilling) ComplianceReport(context.Context, commercial.ComplianceRequest) (string, error) {
	b.requests.Add(1)
	return linkURL, nil
}
func TestComplianceConcurrent(t *testing.T) {
	f := fixture(t)
	jar := f.setupEdition("CLOUD")
	b := &countedBilling{}
	f.auth.SaaS = b
	var wg sync.WaitGroup
	var ok atomic.Int32
	for range 12 {
		wg.Go(func() {
			w := f.send("GET", compliancePath+"?doc_name=soc", "", jar, true)
			switch w.Code {
			case 200:
				ok.Add(1)
			case 429:
			default:
				t.Error(w.Code)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 4 || b.requests.Load() != 4 {
		t.Fatal(ok.Load(), b.requests.Load())
	}
}
