package transport

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) startOAuth(trigger bool) action {
	return func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		if trigger {
			if _, err := a.Service.AuthorizeTriggerEditor(r.Context(), "plugin_preferences"); err != nil {
				return err
			}
		}
		provider := pathProvider(r)
		key, err := oauthProvider(provider, trigger)
		if err != nil {
			return err
		}
		out, nonce, err := a.Service.StartPluginOAuth(r.Context(), sc, key, provider, r.URL.Query().Get("visibility"))
		if err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{Name: "context_id", Value: nonce, MaxAge: int(domain.OAuthTTL.Seconds()), Path: "/", HttpOnly: true, Secure: a.Service.Auth.Config.SecureCookies(), SameSite: http.SameSiteLaxMode})
		httpserver.WriteJSON(w, 200, out)
		return nil
	}
}
func guestOAuthError(w http.ResponseWriter) {
	httpserver.WriteError(w, 400, "connection_oauth_failed", "OAuth authorization could not be completed. Start authorization again.")
}

func (a API) finishOAuth(trigger bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provider := pathProvider(r)
		// Redirect to the Web API holding the initiating cookie before trying
		// the independent workspace flow. Never consume its nonce on this host.
		if states := r.URL.Query()["state"]; !trigger && len(states) == 1 && a.Service.GuestOAuthRoute != nil {
			target, err := a.Service.GuestOAuthRoute(r.Context(), states[0], provider)
			if err != nil {
				guestOAuthError(w)
				return
			}
			if target != "" {
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Referrer-Policy", "no-referrer")
				http.Redirect(w, r, target+"?"+r.URL.RawQuery, http.StatusFound)
				return
			}
		}
		key, err := oauthProvider(provider, trigger)
		if err != nil {
			failure(w, err)
			return
		}
		nonce := ""
		if cookie, err := r.Cookie("context_id"); err == nil {
			nonce = cookie.Value
		}
		if !trigger && strings.HasPrefix(nonce, "end-user.") {
			guestOAuthError(w)
			return
		}
		connection, err := a.Service.FinishPluginOAuth(r.Context(), key, provider, nonce, r.URL.RawQuery)
		if err != nil {
			failure(w, err)
			return
		}
		redirect := strings.TrimRight(a.Service.Auth.Config.ConsoleWebURL, "/") + "/oauth-callback"
		if connection != "" {
			redirect += "?connection_id=" + url.QueryEscape(connection)
		}
		http.Redirect(w, r, redirect, http.StatusFound)
	}
}
