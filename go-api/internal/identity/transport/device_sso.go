package transport

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const deviceGrantCookie = "device_approval_grant"

var safeDeviceCode = regexp.MustCompile("^[A-Z0-9-]{1,16}$")

// The original four browser routes use plain Flask HTTP exceptions.
// Only send public rejection messages. In particular, keep the assertion,
// approval grant and upstream error details out of the response.
func deviceSSOError(w http.ResponseWriter, err error) {
	status, message := 500, "Internal Server Error"
	var rejection *domain.Rejection
	if errors.As(err, &rejection) {
		status, message = rejection.Status, rejection.Message
	}
	title := http.StatusText(status)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html>\n<html lang=en>\n<title>%d %s</title>\n<h1>%s</h1>\n<p>%s</p>\n", status, title, title, html.EscapeString(message))
}

func (o *OpenAPI) deviceSSO(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if !o.Auth.DeviceSSOEnabled(r.Context()) {
			deviceSSOError(w, domain.Reject(404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again."))
			return
		}
		next(w, r)
	}
}

func (o *OpenAPI) setDeviceGrant(w http.ResponseWriter, grant string) {
	age := int(usecase.DeviceApprovalTTL / time.Second)
	if grant == "" {
		age = -1
	}
	http.SetCookie(w, &http.Cookie{Name: deviceGrantCookie, Value: grant, Path: strings.TrimSuffix(devicePath, "/"), MaxAge: age, Secure: o.Auth.Config.SecureCookies(), HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func deviceGrant(r *http.Request) string {
	if cookie, err := r.Cookie(deviceGrantCookie); err == nil {
		return cookie.Value
	}
	return ""
}

func (o *OpenAPI) initiateDeviceSSO(w http.ResponseWriter, r *http.Request) {
	if err := o.deviceStartLimit(r, o.authIP(r)); err != nil {
		deviceSSOError(w, err)
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("user_code"))
	if code == "" {
		deviceSSOError(w, domain.Reject(400, "bad_request", "user_code required"))
		return
	}
	target, err := o.Auth.InitiateDeviceSSO(r.Context(), code)
	if err != nil {
		deviceSSOError(w, err)
		return
	}
	o.setDeviceGrant(w, "")
	w.Header().Set("Location", target)
	w.WriteHeader(http.StatusFound)
}

func (o *OpenAPI) completeDeviceSSO(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	result, err := o.Auth.CompleteDeviceSSO(r.Context(), q.Get("sso_assertion"), q.Get("sso_error"), q.Get("user_code"))
	if err == nil && result.Grant != "" {
		o.setDeviceGrant(w, result.Grant)
		w.Header().Set("Location", "/device?sso_verified=1")
	} else {
		problem := "sso_failed"
		if err == nil && result.ErrorCode == "email_belongs_to_dify_account" {
			problem = result.ErrorCode
		}
		values := url.Values{"sso_error": {problem}}
		if err == nil && safeDeviceCode.MatchString(result.UserCode) {
			values.Set("user_code", result.UserCode)
		}
		w.Header().Set("Location", "/device?"+values.Encode())
	}
	w.WriteHeader(http.StatusFound)
}

func (o *OpenAPI) deviceApprovalContext(w http.ResponseWriter, r *http.Request) {
	view, ok := o.Auth.DeviceApprovalContext(deviceGrant(r))
	if !ok {
		deviceSSOError(w, domain.Reject(401, "unauthorized", "no_session"))
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, view)
}

func (o *OpenAPI) approveExternalDevice(w http.ResponseWriter, r *http.Request) {
	input, invalid := readDeviceInput(w, r, "user_code")
	if invalid != nil {
		deviceSSOError(w, invalid)
		return
	}
	err := o.Auth.ApproveExternalDevice(r.Context(), deviceGrant(r), r.Header.Get("X-CSRF-Token"), input["user_code"])
	if err != nil {
		deviceSSOError(w, err)
		return
	}
	o.setDeviceGrant(w, "")
	httpserver.WriteJSON(w, http.StatusOK, map[string]string{"status": "approved"})
}
