package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) registerPasswordFlows(mux *http.ServeMux) {
	for path, handler := range map[string]http.HandlerFunc{
		"email-register":            c.registerAccount,
		"email-register/send-email": c.sendAccountCode,
		"email-register/validity":   c.verifyAccountCode,
		"forgot-password":           c.sendAccountCode,
		"reset-password":            c.sendAccountCode,
		"forgot-password/validity":  c.verifyAccountCode,
		"forgot-password/resets":    c.resetPassword,
	} {
		mux.HandleFunc("POST "+prefix+path, func(w http.ResponseWriter, r *http.Request) {
			if err := c.Auth.RequireInstalled(r.Context()); err != nil {
				WriteError(w, err)
				return
			}
			if err := c.Auth.RequirePasswordLogin(r.Context()); err != nil {
				WriteError(w, err)
				return
			}
			if strings.HasPrefix(path, "email-register") {
				if err := c.Auth.RequireRegistration(r.Context()); err != nil {
					WriteError(w, err)
					return
				}
			}
			handler(w, r)
		})
	}
}

type sendCodeForm struct {
	Email    string `json:"email"`
	Language string `json:"language"`
}

type verifyCodeForm struct {
	Email string  `json:"email"`
	Code  *string `json:"code"`
	Token string  `json:"token"`
}

type passwordForm struct {
	Token    string `json:"token"`
	Password string `json:"new_password"`
	Confirm  string `json:"password_confirm"`
}

func decodeConsoleForm(w http.ResponseWriter, r *http.Request, dest any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err := dec.Decode(dest); err != nil || dec.Decode(new(any)) != io.EOF {
		invalid(w, "Invalid request parameters.")
		return false
	}
	return true
}

func (f *sendCodeForm) valid() bool {
	f.Email = strings.TrimSpace(f.Email)
	return validEmail(f.Email)
}

func (f *verifyCodeForm) valid() bool {
	f.Email = strings.TrimSpace(f.Email)
	return validEmail(f.Email) && f.Code != nil && f.Token != ""
}

func (f passwordForm) valid() bool {
	return f.Token != "" && domain.ValidPassword(f.Password) && domain.ValidPassword(f.Confirm)
}

func (c Console) sendAccountCode(w http.ResponseWriter, r *http.Request) {
	var f sendCodeForm
	if !decodeConsoleForm(w, r, &f) {
		return
	}
	if !f.valid() {
		invalid(w, "Invalid email.")
		return
	}
	var id string
	var err error
	if r.URL.Path == prefix+"email-register/send-email" {
		id, err = c.Auth.SendRegistrationCode(r.Context(), f.Email, f.Language, httpserver.RemoteIP(r))
	} else {
		id, err = c.Auth.SendPasswordReset(r.Context(), f.Email, f.Language, httpserver.RemoteIP(r), r.URL.Path == prefix+"reset-password")
	}
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"result": "success", "data": id})
}

func (c Console) verifyAccountCode(w http.ResponseWriter, r *http.Request) {
	var f verifyCodeForm
	if !decodeConsoleForm(w, r, &f) {
		return
	}
	if !f.valid() {
		invalid(w, "Invalid verification parameters.")
		return
	}
	token, err := c.Auth.VerifyEmailCode(r.Context(), f.Email, f.Token, *f.Code, r.URL.Path == prefix+"email-register/validity")
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"is_valid": true, "email": strings.ToLower(f.Email), "token": token})
}

func (c Console) resetPassword(w http.ResponseWriter, r *http.Request) {
	var f passwordForm
	if !decodeConsoleForm(w, r, &f) {
		return
	}
	if !f.valid() {
		invalid(w, "Invalid reset parameters.")
		return
	}
	if err := c.Auth.ResetPassword(r.Context(), f.Token, f.Password, f.Confirm); err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]string{"result": "success"})
}

func (c Console) registerAccount(w http.ResponseWriter, r *http.Request) {
	var f struct {
		passwordForm
		Language string  `json:"language"`
		Timezone *string `json:"timezone"`
	}
	if !decodeConsoleForm(w, r, &f) {
		return
	}
	if !f.valid() {
		invalid(w, "Invalid registration parameters.")
		return
	}
	zone := ""
	if f.Timezone != nil {
		zone = *f.Timezone
		if _, err := time.LoadLocation(zone); err != nil || zone == "" || zone == "Local" {
			invalid(w, "Invalid timezone.")
			return
		}
	}
	tokens, err := c.Auth.RegisterEmail(r.Context(), f.Token, f.Password, f.Confirm, f.Language, zone, httpserver.RemoteIP(r))
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, map[string]any{"result": "success", "data": map[string]string{
		"access_token": tokens.Access, "refresh_token": tokens.Refresh, "csrf_token": tokens.CSRF,
	}})
}
