package transport

import (
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func sessionLicenseRequired(path string) bool {
	if strings.HasPrefix(path, "/api/") {
		return !strings.HasPrefix(path, "/api/system-features")
	}
	if !strings.HasPrefix(path, prefix) {
		return false
	}
	// Keep the sign-in page, license notice and setup flow reachable.
	for _, exempt := range []string{
		"system-features", "setup", "init", "login", "features",
		"account/profile", "workspaces/current", "version", "activate/check",
	} {
		if strings.HasPrefix(path, prefix+exempt) {
			return false
		}
	}
	return true
}

func (c Console) clearAuthCookies(w http.ResponseWriter) {
	for _, name := range []string{"access_token", "refresh_token", "csrf_token"} {
		c.setCookie(w, name, "", 0)
	}
}

// EnterpriseLicense leaves signed files, liveness and the Enterprise control
// plane available for in-flight jobs and license recovery.
func (c Console) EnterpriseLicense(next http.Handler) http.Handler {
	if !c.Auth.Config.EnterpriseEnabled {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		bearer := strings.HasPrefix(path, "/v1") || strings.HasPrefix(path, "/mcp")
		webhook := strings.HasPrefix(path, "/triggers")
		if !bearer && !webhook && !sessionLicenseRequired(path) {
			next.ServeHTTP(w, r)
			return
		}
		status := c.Auth.AdmissionLicense(r.Context())
		switch status {
		case "active", "expiring", "none":
			next.ServeHTTP(w, r)
			return
		}
		switch {
		case bearer:
			httpserver.WriteError(w, 403, "forbidden", "license_required")
		case webhook:
			// Webhook senders can retry after the administrator restores service.
			httpserver.WriteError(w, 503, "service_unavailable", "license_required")
		default:
			message := "Unable to verify enterprise license. Please contact your administrator."
			if status != "" {
				message = "Enterprise license is " + status + ". Please contact your administrator."
			}
			c.clearAuthCookies(w)
			WriteError(w, domain.Reject(401, "unauthorized_and_force_logout", message))
		}
	})
}
