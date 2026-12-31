package transport

import (
	"encoding/base64"
	"net/http"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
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
	token, err := c.Auth.SendLoginCode(r.Context(), in.Email, in.Language, in.Turnstile, httpserver.RemoteIP(r))
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]string{"result": "success", "data": token})
}

func (c Console) verifyLoginCode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		verifyCodeForm
		loginOptions
		Language string  `json:"language"`
		Timezone *string `json:"timezone"`
		Invite   *string `json:"invite_token"`
	}
	in.Mode = "console"
	if !decodeConsoleForm(w, r, &in) {
		return
	}
	token, err := uuid.Parse(in.Token)
	if !in.valid() || !in.validOptions() || err != nil {
		invalid(w, "Invalid email login parameters.")
		return
	}
	zone := ""
	if in.Timezone != nil {
		zone = *in.Timezone
		if _, err = time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" {
			invalid(w, "Invalid timezone.")
			return
		}
	}
	if !c.loginMode(w, in.Mode, in.Invite) {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(*in.Code)
	if err != nil || !utf8.Valid(raw) {
		httpserver.WriteError(w, 400, "email_code_error", "Invalid encrypted code")
		return
	}
	t, err := c.Auth.LoginWithCode(r.Context(), usecase.CodeLogin{
		Email: in.Email, Code: string(raw), Token: token.String(), Turnstile: in.Turnstile, Language: in.Language, Zone: zone, IP: httpserver.RemoteIP(r), Invitation: in.Invite, EndUser: in.Mode == "end_user",
	})
	if err != nil {
		WriteError(w, err)
		return
	}
	c.tokens(w, t)
	httpserver.WriteJSON(w, http.StatusOK, map[string]string{"result": "success"})
}
