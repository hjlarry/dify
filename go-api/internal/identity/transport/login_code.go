package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) codeLoginRequired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := c.Auth.RequireInstalled(r.Context()); err != nil {
			WriteError(w, err)
			return
		}
		if err := c.Auth.RequireCodeLogin(r.Context()); err != nil {
			WriteError(w, err)
			return
		}
		next(w, r)
	}
}

type loginOptions struct {
	Mode      string `json:"mode"`
	Turnstile string `json:"turnstile_token"`
}

func (o loginOptions) validOptions() bool {
	return (o.Mode == "console" || o.Mode == "end_user") && utf8.RuneCountInString(o.Turnstile) <= 2048
}

func (c Console) loginMode(w http.ResponseWriter, mode string, invite *string) bool {
	if mode != "end_user" {
		return true
	}
	if !c.Auth.Config.WebappAccountLogin {
		WriteError(w, domain.Reject(403, "forbidden", "End User login is not enabled."))
		return false
	}
	if invite != nil {
		WriteError(w, domain.Reject(400, "invalid_param", "End User login cannot accept a workspace invitation."))
		return false
	}
	return true
}

func (c Console) sendLoginCode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		sendCodeForm
		loginOptions
	}
	in.Mode = "console"
	if !decodeConsoleForm(w, r, &in) {
		return
	}
	if !in.valid() || !in.validOptions() {
		invalid(w, "Invalid email login parameters.")
		return
	}
	if !c.loginMode(w, in.Mode, nil) {
		return
	}
	token, err := c.Auth.SendLoginCode(r.Context(), in.Email, in.Language, in.Turnstile, remoteIP(r))
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]string{"result": "success", "data": token})
}
