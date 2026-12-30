package transport

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) registerPasswordReset(mux *http.ServeMux) {
	for path, handler := range map[string]http.HandlerFunc{
		"forgot-password":          c.sendReset,
		"reset-password":           c.sendReset,
		"forgot-password/validity": c.verifyReset,
		"forgot-password/resets":   c.resetPassword,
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

func validEmailForm(w http.ResponseWriter, r *http.Request, dest any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err := dec.Decode(dest); err != nil || dec.Decode(new(any)) != io.EOF {
		invalid(w, "Invalid account parameters.")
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
	return f.Token != "" && validPassword(f.Password) && validPassword(f.Confirm)
}

func (c Console) sendReset(w http.ResponseWriter, r *http.Request) {
	var f sendCodeForm
	if !validEmailForm(w, r, &f) {
		return
	}
	if !f.valid() {
		invalid(w, "Invalid email.")
		return
	}
	id, err := c.Auth.SendPasswordReset(r.Context(), f.Email, f.Language, remoteIP(r), r.URL.Path == prefix+"reset-password")
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"result": "success", "data": id})
}

func (c Console) verifyReset(w http.ResponseWriter, r *http.Request) {
	var f verifyCodeForm
	if !validEmailForm(w, r, &f) {
		return
	}
	if !f.valid() {
		invalid(w, "Invalid verification parameters.")
		return
	}
	token, err := c.Auth.VerifyPasswordReset(r.Context(), f.Email, f.Token, *f.Code)
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"is_valid": true, "email": strings.ToLower(f.Email), "token": token})
}

func (c Console) resetPassword(w http.ResponseWriter, r *http.Request) {
	var f passwordForm
	if !validEmailForm(w, r, &f) {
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
