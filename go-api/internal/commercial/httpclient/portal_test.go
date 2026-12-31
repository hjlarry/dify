package httpclient_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestBillingPortal(t *testing.T) {
	const link = "https://billing.example.org/resource?tag=one%2Btwo"
	const email = "test+alias@example.org"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Billing-Api-Secret-Key") != "local" {
			t.Error("billing authentication")
		}
		q := r.URL.Query()
		reject := func(status int, reason string) { w.WriteHeader(status); _, _ = fmt.Fprintf(w, `{"reason":%q}`, reason) }
		if r.Method == "GET" && (q.Get("prefilled_email") != email || q.Get("tenant_id") != "t") {
			t.Error(q)
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/subscription/payment-link":
			if q.Get("interval") == "month" {
				reject(409, "ANNUAL_DISCOUNT_ACTIVE")
				return
			}
			if q.Get("plan") != "professional" || q.Get("interval") != "year" || len(q) != 4 {
				t.Error(q)
			}
		case "GET /v1/invoices":
			if len(q) != 2 {
				t.Error(q)
			}
		case "POST /v1/compliance/download":
			var b map[string]string
			if json.NewDecoder(r.Body).Decode(&b) != nil || len(b) != 5 || b["account_id"] != "a" || b["tenant_id"] != "t" || b["ip_address"] != "192.0.2.10" || b["device_info"] != "Device" {
				t.Error(b)
			}
			switch b["doc_name"] {
			case "malformed":
				_, _ = fmt.Fprint(w, `{}`)
				return
			case "down":
				reject(429, "")
				return
			case "report":
			default:
				reject(400, b["doc_name"])
				return
			}
		default:
			t.Error(r.Method, r.URL)
		}
		_, _ = fmt.Fprintf(w, `{"url":%q}`, link)
	}))
	defer srv.Close()
	c, _, err := httpclient.New(config.Config{Edition: "CLOUD", BillingAPIURL: srv.URL + "/v1", BillingAPISecretKey: "local"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if got, err := c.PaymentLink(ctx, "t", email, "professional", "year"); got != link || err != nil {
		t.Fatal(got, err)
	}
	if _, err := c.PaymentLink(ctx, "t", email, "team", "month"); !errors.Is(err, commercial.ErrAnnualDiscount) {
		t.Fatal(err)
	}
	if got, err := c.Invoices(ctx, "t", email); got != link || err != nil {
		t.Fatal(got, err)
	}
	req := commercial.ComplianceRequest{Account: "a", Tenant: "t", IP: "192.0.2.10", Device: "Device", Name: "report"}
	if got, err := c.ComplianceReport(ctx, req); got != link || err != nil {
		t.Fatal(got, err)
	}
	for reason, want := range map[string]error{"COMPLIANCE_DOCUMENT_NOT_FOUND": commercial.ErrComplianceDocument, "COMPLIANCE_DOWNLOAD_FORBIDDEN": commercial.ErrCompliancePlan, "REQUEST_IN_PROGRESS": commercial.ErrBillingBusy, "down": commercial.ErrBillingUnavailable, "malformed": commercial.ErrBillingResponse, "ANNUAL_DISCOUNT_ACTIVE": commercial.ErrBillingResponse} {
		req.Name = reason
		if _, err := c.ComplianceReport(ctx, req); !errors.Is(err, want) {
			t.Error(reason, err)
		}
	}
}
