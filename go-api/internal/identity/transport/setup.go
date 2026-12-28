package transport

import (
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const setupCookie = "init_validate"

func (c Console) initStatus(w http.ResponseWriter, r *http.Request) {
	status := "finished"
	if !c.Auth.InitVerified(c.cookie(r, setupCookie)) {
		ready, err := c.Auth.Installed(r.Context())
		if err != nil {
			WriteError(w, err)
			return
		}
		if !ready {
			status = "not_started"
		}
	}
	httpserver.WriteJSON(w, 200, map[string]string{"status": status})
}
func (c Console) validateInit(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password *string }
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	if in.Password == nil {
		httpserver.MissingFields(w, "password")
		return
	}
	if utf8.RuneCountInString(*in.Password) > 30 {
		invalid(w, "Initialization password is too long.")
		return
	}
	token, err := c.Auth.CheckInit(r.Context(), *in.Password)
	c.setCookie(w, setupCookie, token, time.Hour)
	if err != nil {
		WriteError(w, err)
		return
	}
	httpserver.WriteJSON(w, 201, map[string]string{"result": "success"})
}

func (c Console) setupStatus(w http.ResponseWriter, r *http.Request) {
	step := "finished"
	var setupAt any
	if c.Auth.Config.Edition != "CLOUD" {
		state, err := c.Auth.Accounts.Setup(r.Context())
		if err != nil {
			WriteError(w, err)
			return
		}
		if state.At == nil {
			step = "not_started"
		} else {
			setupAt = state.At.Format("2006-01-02T15:04:05")
		}
	}
	httpserver.WriteJSON(w, 200, map[string]any{"step": step, "setup_at": setupAt})
}

var letter = regexp.MustCompile("[a-zA-Z]")
var digit = regexp.MustCompile(`\p{Nd}`)

func validPassword(password string) bool {
	return utf8.RuneCountInString(password) >= 8 && !strings.Contains(password, "\n") && letter.MatchString(password) && digit.MatchString(password)
}

func (c Console) install(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email, Name, Password *string
		Language              string
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return
	}
	var missing []string
	if in.Email == nil {
		missing = append(missing, "email")
	}
	if in.Name == nil {
		missing = append(missing, "name")
	}
	if in.Password == nil {
		missing = append(missing, "password")
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return
	}
	if !validEmail(*in.Email) || utf8.RuneCountInString(*in.Name) > 30 {
		invalid(w, "Invalid name or email.")
		return
	}
	password := *in.Password
	if !validPassword(password) {
		invalid(w, "Password must contain letters and numbers, and the length must be at least 8 characters.")
		return
	}
	err := c.Auth.Install(r.Context(), *in.Name, *in.Email, password, in.Language, remoteIP(r), c.cookie(r, setupCookie))
	if err != nil {
		WriteError(w, err)
		return
	}
	if c.cookie(r, setupCookie) != "" {
		c.setCookie(w, setupCookie, "", 0)
	}
	httpserver.WriteJSON(w, 201, map[string]string{"result": "success"})
}
