package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func accessError(w http.ResponseWriter, status int, code, message, hint string) {
	httpserver.WriteJSON(w, status, domain.View{"code": code, "message": message, "status": status, "hint": hint})
}

func writeOpenAccessError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, domain.ErrPublicAccess):
		accessError(w, 403, domain.ErrPublicAccess.Code, err.Error(), "Use private_all or sso_verified.")
	case errors.Is(err, commercial.ErrWebAppAccess):
		accessError(w, 503, "webapp_access_unavailable", "Web-app access could not be read or changed.", "Enterprise is unreachable or did not answer.")
	default:
		fail(w, err)
	}
}

func (a API) openWebAccess(mode string) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, caller identity.OpenCaller) {
		if !matchOpenMode(w, caller.App.Mode, mode) {
			return
		}
		if a.Service.Auth.Config.Edition != "ENTERPRISE" {
			httpserver.WriteError(w, 403, "webapp_access_requires_ee", "Web-app access control needs Dify Enterprise with web-app sign-in turned on.")
			return
		}
		write := r.Method == "PUT"
		scope, err := a.Service.OpenSettingScope(r.Context(), caller, "access", write)
		if err != nil {
			writeOpenAccessError(w, err)
			return
		}
		var change commercial.WebAccess
		if write {
			b, ok := httpserver.ReadOpenBody(w, r, "WebAppAccessPayload", 1<<20)
			if !ok {
				return
			}
			if value, present := b.Take("access_mode", true); present {
				change.Mode, _ = value.(string)
				if !change.Known() {
					b.Reject("access_mode", "enum", "Input should be 'public', 'private', 'private_all' or 'sso_verified'")
				}
			}
			if !b.Valid(w) {
				return
			}
			if change.Mode == "private" {
				accessError(w, 400, "webapp_access_mode_console_only", "Member lists for access_mode private must be chosen in the Dify console.", "Use public, private_all or sso_verified here.")
				return
			}
			if err = a.Service.SetWebAccess(r.Context(), scope.App, change); err != nil {
				writeOpenAccessError(w, err)
				return
			}
		} else {
			change.Mode, err = a.Service.Auth.Enterprise.WebAppAccessMode(r.Context(), scope.App)
			if err != nil {
				writeOpenAccessError(w, commercial.ErrWebAppAccess)
				return
			}
		}
		httpserver.WriteJSON(w, 200, domain.View{"access_mode": change.Mode})
	}
}

func (a API) consoleWebAccess(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	cfg := a.Service.Auth.Config
	if cfg.Edition != "ENTERPRISE" {
		return identity.Reject(404, "not_found", "Not found")
	}
	if cookie, err := r.Cookie(cfg.CookieName("access_token")); err != nil || cookie.Value == "" {
		return identity.ErrSession
	}
	write := r.Method == "PUT"
	_, err := a.Service.ConsoleSetting(r.Context(), scope, "access", write)
	if err == nil && write {
		var change commercial.WebAccess
		if !httpserver.DecodeJSON(w, r, &change, bodyLimit) {
			return nil
		}
		err = a.Service.SetWebAccess(r.Context(), scope.App, change)
		if err == nil {
			httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
			return nil
		}
	} else if err == nil {
		groups, readErr := a.Service.Auth.Enterprise.WebAppSubjects(r.Context(), scope.App)
		if readErr == nil {
			httpserver.WriteJSON(w, 200, groups)
			return nil
		}
		err = commercial.ErrWebAppAccess
	}
	switch {
	case errors.Is(err, commercial.ErrWebAppAccess):
		return identity.Reject(503, "webapp_access_unavailable", "The app access service is unavailable. Please try again later.")
	case errors.Is(err, domain.ErrPublicAccess):
		return identity.Reject(403, "webapp_public_access_disabled", "Public web app access is disabled on this server.")
	case errors.Is(err, domain.ErrAccessDenied):
		return domain.ErrForbidden
	}
	return err
}
