package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) webFormLimit(kind string, next http.HandlerFunc) http.HandlerFunc {
	cfg := a.Apps.Auth.Config
	proxies := httpserver.ParseTrustedProxies(cfg.TrustedProxyCIDRs)
	limit, window := cfg.WebFormRequests, cfg.WebFormWindowSeconds
	if limit <= 0 {
		limit = 30
	}
	if window <= 0 {
		window = 60
	}
	return func(w http.ResponseWriter, r *http.Request) {
		key := "web_form_" + kind + "_rate_limit:" + proxies.ClientIP(r)
		ok, err := a.Apps.Apps.TakeWebRequest(r.Context(), key, limit, window)
		if err != nil {
			reject(w, err)
			return
		}
		if !ok {
			httpserver.WriteError(w, 429, "web_form_rate_limit_exceeded", "Too many form requests. Please try again later.")
			return
		}
		next(w, r)
	}
}

func (a API) webForm(w http.ResponseWriter, r *http.Request) {
	forms := a.Service.FormService()
	if forms == nil {
		formError(w, "", domain.ErrNoForm)
		return
	}
	token := r.PathValue("token")
	if r.Method == "POST" {
		var b payload
		if err := decodeBody(w, r, &b); err != nil {
			reject(w, err)
			return
		}
		if b.Inputs == nil {
			httpserver.MissingFields(w, "inputs")
			return
		}
		if b.Action == "" {
			httpserver.MissingFields(w, "action")
			return
		}
		f, err := forms.SubmitLink(r.Context(), token, b.Action, b.Inputs, a.Service.FormFileResolver)
		if err != nil {
			formError(w, f.ID, err)
			return
		}
		a.Launcher.Start(f.Run)
		httpserver.WriteJSON(w, 200, engine.Fields{})
		return
	}
	f, _, err := forms.ActiveLink(r.Context(), token)
	if err != nil {
		formError(w, f.ID, err)
		return
	}
	site, err := a.Apps.FormSite(r.Context(), f.Tenant, f.App, a.Service.Knowledge.Files)
	if err != nil {
		reject(w, err)
		return
	}
	result := usecase.FormDefinition(f)
	result["site"] = site
	httpserver.WriteJSON(w, 200, result)
}

func (a API) webFormGrant(w http.ResponseWriter, r *http.Request) {
	f, token, err := a.Service.IssueFormUpload(r.Context(), r.PathValue("token"))
	if err != nil {
		formError(w, f.ID, err)
		return
	}
	httpserver.WriteJSON(w, 200, engine.Fields{"upload_token": token, "expires_at": f.Expires.Unix()})
}
