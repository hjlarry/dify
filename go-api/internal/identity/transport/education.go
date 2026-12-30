package transport

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c Console) education(w http.ResponseWriter, r *http.Request) {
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
		respond(w, map[string]string{"message": message}, billingError(err))
	case r.URL.Path == prefix+"account/education/verify":
		v, err := c.Auth.VerifyEducation(ctx, sc.AccountID)
		respond(w, v, billingError(err))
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
		respond(w, data, billingError(err))
	default:
		status, err := c.Auth.SaaS.EducationStatus(ctx, sc.AccountID)
		respond(w, status, billingError(err))
	}
}
