package transport

import (
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c Console) sendDeletionCode(w http.ResponseWriter, r *http.Request) {
	sc, _ := domain.Console(r.Context())
	token, err := c.Auth.SendDeletionCode(r.Context(), sc.AccountID)
	respond(w, map[string]string{"result": "success", "data": token}, err)
}

func (c Console) requestDeletion(w http.ResponseWriter, r *http.Request) {
	var f struct {
		Token *string `json:"token"`
		Code  *string `json:"code"`
	}
	if !decodeConsoleForm(w, r, &f) {
		return
	}
	if f.Token == nil || f.Code == nil {
		invalid(w, "Invalid request parameters.")
		return
	}
	sc, _ := domain.Console(r.Context())
	err := c.Auth.RequestDeletion(r.Context(), sc.AccountID, *f.Token, *f.Code)
	respond(w, map[string]string{"result": "success"}, err)
}

// The browser can submit feedback after the account has gone away.
func (c Console) deletionFeedback(w http.ResponseWriter, r *http.Request) {
	if err := c.Auth.RequireInstalled(r.Context()); err != nil {
		WriteError(w, err)
		return
	}
	var f struct {
		Email    string  `json:"email"`
		Feedback *string `json:"feedback"`
	}
	if !decodeConsoleForm(w, r, &f) {
		return
	}
	email := strings.TrimSpace(f.Email)
	if f.Feedback == nil || !validEmail(email) {
		invalid(w, "Invalid request parameters.")
		return
	}
	err := c.Auth.SaaS.AccountDeletionFeedback(r.Context(), email, *f.Feedback)
	respond(w, map[string]string{"result": "success"}, err)
}
