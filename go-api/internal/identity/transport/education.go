package transport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func educationError(err error) error {
	switch {
	case errors.Is(err, commercial.ErrEducationVerify):
		return domain.Reject(400, "education_verify_failed", "We couldn't verify your education status.")
	case errors.Is(err, commercial.ErrEducationActivate):
		return domain.Reject(400, "education_activate_failed", "We couldn't activate your education discount.")
	case errors.Is(err, commercial.ErrBillingBusy):
		return domain.Reject(429, "billing_request_in_progress", "A previous request is still being processed. Please try again shortly.")
	case errors.Is(err, commercial.ErrBillingResponse):
		return domain.Reject(502, "billing_operation_failed", "We couldn't complete this request. Please try again. If the problem persists, contact support.")
	case errors.Is(err, commercial.ErrBillingUnavailable):
		return domain.Reject(503, "billing_unavailable", "This operation is temporarily unavailable. Please try again later.")
	}
	return err
}

func (c Console) education(w http.ResponseWriter, r *http.Request) {
	if c.Auth.Config.Edition != "CLOUD" {
		WriteError(w, domain.Reject(404, "not_found", "Not Found"))
		return
	}
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	switch {
	case r.Method == "POST":
		var f struct {
			Token       *string `json:"token"`
			Institution *string `json:"institution"`
			Role        *string `json:"role"`
		}
		if !decodeConsoleForm(w, r, &f) {
			return
		}
		if f.Token == nil || f.Institution == nil || f.Role == nil {
			invalid(w, "Invalid request parameters.")
			return
		}
		message, err := c.Auth.ActivateEducation(ctx, sc, *f.Token, *f.Institution, *f.Role)
		respond(w, map[string]string{"message": message}, educationError(err))
	case r.URL.Path == prefix+"account/education/verify":
		v, err := c.Auth.VerifyEducation(ctx, sc.AccountID)
		respond(w, v, educationError(err))
	case r.URL.Path == prefix+"account/education/autocomplete":
		q := r.URL.Query()
		page, limit := 0, 20
		var err error
		if q.Has("page") {
			page, err = strconv.Atoi(strings.TrimSpace(q.Get("page")))
		}
		if err == nil && q.Has("limit") {
			limit, err = strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		}
		if err != nil || !q.Has("keywords") {
			invalid(w, "Invalid request parameters.")
			return
		}
		data, err := c.Auth.SaaS.EducationInstitutions(ctx, q.Get("keywords"), page, limit)
		respond(w, data, educationError(err))
	default:
		status, err := c.Auth.SaaS.EducationStatus(ctx, sc.AccountID)
		respond(w, status, educationError(err))
	}
}
