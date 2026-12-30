package transport

import (
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) checkEmailAvailable(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	var in struct {
		Email string `json:"email"`
	}
	if !decodeConsoleForm(w, r, &in) {
		return
	}
	email := strings.TrimSpace(in.Email)
	if !validEmail(email) {
		invalid(w, "Invalid email.")
		return
	}
	if err := c.Auth.CheckEmailAvailable(r.Context(), sc.AccountID, email); err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]string{"result": "success"})
}

func (c Console) accountIntegrations(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	bound, err := c.Auth.Accounts.Integrations(r.Context(), sc.AccountID)
	if err != nil {
		WriteError(w, err)
		return
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	base := scheme + "://" + r.Host + prefix + "oauth/login/"
	data := make([]map[string]any, 0, 2)
	for _, provider := range []string{"github", "google"} {
		created, ok := bound[provider]
		entry := map[string]any{"provider": provider, "created_at": nil, "is_bound": ok, "link": nil}
		if ok {
			entry["created_at"] = created
		} else {
			entry["link"] = base + provider
		}
		data = append(data, entry)
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (c Console) changeEmail(w http.ResponseWriter, r *http.Request) {
	if c.Auth.Config.EnterpriseEnabled || !c.Auth.Config.ChangeEmail {
		WriteError(w, domain.Reject(http.StatusForbidden, "forbidden", "Forbidden"))
		return
	}
	sc, _ := domain.Console(r.Context())
	switch r.URL.Path {
	case prefix + "account/change-email/validity":
		var f verifyCodeForm
		if !decodeConsoleForm(w, r, &f) {
			return
		}
		if !f.valid() {
			invalid(w, "Invalid request parameters.")
			return
		}
		token, err := c.Auth.VerifyChangeEmail(r.Context(), sc.AccountID, f.Email, f.Token, *f.Code)
		respond(w, map[string]any{"is_valid": true, "email": strings.ToLower(f.Email), "token": token}, err)
	case prefix + "account/change-email/reset":
		var f struct {
			Email string `json:"new_email"`
			Token string `json:"token"`
		}
		if !decodeConsoleForm(w, r, &f) {
			return
		}
		email := strings.TrimSpace(f.Email)
		if !validEmail(email) || f.Token == "" {
			invalid(w, "Invalid request parameters.")
			return
		}
		p, err := c.Auth.ResetEmail(r.Context(), sc, email, f.Token)
		respond(w, p, err)
	default:
		var f struct {
			sendCodeForm
			Phase string `json:"phase"`
			Token string `json:"token"`
		}
		if !decodeConsoleForm(w, r, &f) {
			return
		}
		if !f.valid() {
			invalid(w, "Invalid email.")
			return
		}
		token, err := c.Auth.SendChangeEmail(r.Context(), sc.AccountID, f.Email, f.Language, f.Phase, f.Token, remoteIP(r))
		respond(w, map[string]string{"result": "success", "data": token}, err)
	}
}
