package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func billingError(err error) error {
	switch {
	case errors.Is(err, commercial.ErrEducationVerify):
		return domain.Reject(400, "education_verify_failed", "We couldn't verify your education status.")
	case errors.Is(err, commercial.ErrEducationActivate):
		return domain.Reject(400, "education_activate_failed", "We couldn't activate your education discount.")
	case errors.Is(err, commercial.ErrAnnualDiscount):
		return domain.Reject(409, "annual_discount_active", "You can switch to annual billing after your current discount ends.")
	case errors.Is(err, commercial.ErrComplianceDocument):
		return domain.Reject(404, "compliance_document_not_found", "The compliance document was not found.")
	case errors.Is(err, commercial.ErrCompliancePlan):
		return domain.Reject(403, "compliance_download_forbidden", "Your current plan does not allow downloading this compliance document.")
	case errors.Is(err, commercial.ErrBillingBusy):
		return domain.Reject(429, "billing_request_in_progress", "A previous request is still being processed. Please try again shortly.")
	case errors.Is(err, commercial.ErrBillingResponse):
		return domain.Reject(502, "billing_operation_failed", "We couldn't complete this request. Please try again. If the problem persists, contact support.")
	case errors.Is(err, commercial.ErrBillingUnavailable):
		return domain.Reject(503, "billing_unavailable", "This operation is temporarily unavailable. Please try again later.")
	}
	return err
}

func (c Console) billingPortal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	subscription := r.URL.Path == prefix+"billing/subscription"
	scene := "billing_subscription_manage"
	if subscription {
		scene = "billing_manage"
	}
	if err := c.Auth.CheckMemberManager(ctx, sc, scene); err != nil {
		WriteError(w, err)
		return
	}
	var plan, interval string
	if subscription {
		q := r.URL.Query()
		plan, interval = q.Get("plan"), q.Get("interval")
		if (plan != "professional" && plan != "team") || (interval != "month" && interval != "year") {
			invalid(w, "Invalid subscription query.")
			return
		}
	}
	link, err := c.Auth.BillingPortal(ctx, sc, plan, interval)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]string{"url": link}, billingError(err))
}

func (c Console) complianceReport(w http.ResponseWriter, r *http.Request) {
	if !r.URL.Query().Has("doc_name") {
		invalid(w, "Invalid request parameters.")
		return
	}
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	device := r.UserAgent()
	if _, provided := r.Header["User-Agent"]; !provided {
		device = "Unknown device"
	}
	ip := httpserver.ParseTrustedProxies(c.Auth.Config.TrustedProxyCIDRs).ClientIP(r)
	if ip == "" {
		ip = httpserver.RemoteIP(r)
	}
	link, err := c.Auth.ComplianceReport(ctx, sc, r.URL.Query().Get("doc_name"), ip, device)
	w.Header().Set("Cache-Control", "no-store")
	respond(w, map[string]string{"url": link}, billingError(err))
}
