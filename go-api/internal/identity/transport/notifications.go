package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

func (c Console) notifications(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, _ := domain.Console(ctx)
	if r.Method == http.MethodGet {
		result, err := c.Auth.Notifications(ctx, sc.AccountID, r.URL.Query().Get("language"))
		respond(w, result, billingError(err))
		return
	}
	var in struct {
		ID *string `json:"notification_id"`
	}
	if !decodeConsoleForm(w, r, &in) {
		return
	}
	if in.ID == nil {
		invalid(w, "Invalid request parameters.")
		return
	}
	err := c.Auth.SaaS.DismissNotification(ctx, sc.AccountID, *in.ID)
	respond(w, map[string]string{"result": "success"}, billingError(err))
}
