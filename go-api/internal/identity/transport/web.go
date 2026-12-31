package transport

import (
	"cmp"
	"errors"
	"net/http"
	"strings"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (c Console) registerWeb(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/system-features", func(w http.ResponseWriter, r *http.Request) {
		data, err := c.Auth.SystemFeatures(r.Context())
		if err != nil {
			WriteError(w, err)
			return
		}
		delete(data, "webapp_url")
		data["console_web_url"] = strings.TrimRight(c.Auth.Config.ConsoleWebURL, "/")
		httpserver.WriteJSON(w, 200, data)
	})
	mux.HandleFunc("GET /api/passport", c.passport)
	mux.HandleFunc("GET /api/passport/status", c.passportStatus)
	mux.HandleFunc("GET /api/webapp/access-mode", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mode, err := c.Auth.AccessMode(r.Context(), cmp.Or(q.Get("appCode"), q.Get("app_code")), cmp.Or(q.Get("appId"), q.Get("app_id")))
		if err != nil {
			c.WebError(w, r, err)
			return
		}
		httpserver.WriteJSON(w, 200, map[string]string{"access_mode": mode})
	})
	mux.HandleFunc("GET /api/webapp/permission", func(w http.ResponseWriter, r *http.Request) {
		app, code := r.URL.Query().Get("appId"), r.Header.Get("X-App-Code")
		if app == "" || code == "" {
			httpserver.WriteError(w, 400, "invalid_param", "appId must be provided")
			return
		}
		mode, err := c.Auth.AccessMode(r.Context(), "", app)
		if err != nil {
			c.WebError(w, r, err)
			return
		}
		if mode == "private" || mode == "private_all" {
			c.WebError(w, r, domain.ErrWebLogin)
			return
		}
		httpserver.WriteJSON(w, 200, map[string]bool{"result": true})
	})
}

func (c Console) passport(w http.ResponseWriter, r *http.Request) {
	if len(r.Header.Values("X-App-Code")) == 0 {
		c.WebError(w, r, domain.Reject(401, "unauthorized", "X-App-Code header is missing."))
		return
	}
	q := r.URL.Query()
	if q.Get("mode") == "end_user" {
		if c.Auth.Config.WebappAccountLogin {
			httpserver.WriteError(w, 401, "end_user_login_required", "Sign in to use personal connections.")
		} else {
			httpserver.WriteError(w, 403, "forbidden", "End User login is not enabled.")
		}
		return
	}
	if q.Has("mode") && q.Get("mode") != "console" {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid login mode.")
		return
	}
	token, err := c.Auth.IssueWebPassport(r.Context(), r.Header.Get("X-App-Code"), q.Get("user_id"))
	if err != nil {
		c.WebError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, map[string]string{"access_token": token})
}

func (c Console) webPassport(r *http.Request, code string) string {
	if code != "" {
		if cookie, err := r.Cookie(c.Auth.Config.CookieName("passport-" + code)); err == nil && cookie.Value != "" {
			return cookie.Value
		}
	}
	return r.Header.Get("X-App-Passport")
}

func (c Console) passportStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	mode := q.Get("mode")
	if q.Has("mode") && mode != "console" && mode != "end_user" {
		httpserver.WriteError(w, 400, "invalid_param", "Invalid mode.")
		return
	}
	code := cmp.Or(q.Get("app_code"), r.Header.Get("X-App-Code"))
	public, valid, err := c.Auth.PassportStatus(r.Context(), code, q.Get("user_id"), c.webPassport(r, code), mode == "end_user")
	if err != nil {
		c.WebError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]bool{"logged_in": public, "app_logged_in": valid})
}

func (c Console) WebRequired(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		code := r.Header.Get("X-App-Code")
		subject, err := c.Auth.AuthenticateWeb(r.Context(), code, c.webPassport(r, code))
		if err != nil {
			c.WebError(w, r, err)
			return
		}
		next(w, r.WithContext(domain.WithWeb(r.Context(), subject)))
	}
}

func (c Console) WebError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, domain.ErrWebUser) {
		switch r.URL.Path {
		case "/api/site", "/api/parameters", "/api/meta", "/api/passport", "/api/webapp/access-mode":
			err = domain.ErrWebMissing
		}
	}
	if errors.Is(err, domain.ErrWebMissing) {
		body := map[string]any{"status": 404, "code": "app_not_found", "message": "App not found."}
		if ip := httpserver.ParseTrustedProxies(c.Auth.Config.TrustedProxyCIDRs).ClientIP(r); ip != "" {
			body["client_ip"] = ip
		}
		httpserver.WriteAccessJSON(w, 404, body)
		return
	}
	var rejection *domain.Rejection
	if errors.As(err, &rejection) {
		if rejection.Code == "unauthorized" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="api"`)
		}
		httpserver.WriteError(w, rejection.Status, rejection.Code, rejection.Message)
		return
	}
	WriteError(w, err)
}
