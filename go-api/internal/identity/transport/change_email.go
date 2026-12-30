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
