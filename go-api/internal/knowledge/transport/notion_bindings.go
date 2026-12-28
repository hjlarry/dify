package transport

import (
	"cmp"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) notionBindings(mux *http.ServeMux) {
	const integrations = "/console/api/data-source/integrates"
	a.handle(mux, "GET", integrations, "credential_manage", true, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		rows, err := a.Service.NotionIntegrations(r.Context(), s)
		return respond(w, 200, object{"data": rows}, err)
	})
	a.handle(mux, "PATCH", integrations+"/{binding}/{action}", "credential_manage", true, func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		return success(w, a.Service.Store.ToggleNotionBinding(r.Context(), s.Tenant, r.PathValue("binding"), r.PathValue("action")))
	})
	const base = "/console/api/oauth/data-source/"
	const provider = "{provider}"
	a.handle(mux, "GET", base+provider, "credential_manage", true, a.bindingAction("start"))
	a.handle(mux, "GET", base+"binding/"+provider, "", false, a.bindingAction("bind"))
	a.handle(mux, "GET", base+provider+"/{binding}/sync", "", false, a.bindingAction("sync"))
	mux.HandleFunc("GET "+base+"callback/"+provider, a.bindingRedirect)
}
func (a API) bindingAction(op string) action {
	return func(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
		failure := func(reason string) error { return respond(w, 400, object{"error": reason}, nil) }
		code := r.URL.Query().Get("code")
		if op == "bind" && code == "" {
			return failure("Invalid code")
		}
		if r.PathValue("provider") != "notion" {
			return failure("Invalid provider")
		}
		result := object{"result": "success"}
		var err error
		switch op {
		case "start":
			var link string
			link, err = a.Service.NotionConsent(r.Context(), s)
			if errors.Is(err, domain.ErrSourceClient) {
				return failure("Internal secret is not set")
			}
			result = object{"data": link}
		case "bind":
			err = a.Service.BindNotion(r.Context(), s, code)
		case "sync":
			err = a.Service.SyncNotionBinding(r.Context(), s, r.PathValue("binding"))
		}
		if err != nil {
			return failure("OAuth data source process failed")
		}
		return respond(w, 200, result, nil)
	}
}
func (a API) bindingRedirect(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if r.PathValue("provider") != "notion" {
		httpserver.WriteJSON(w, 400, object{"error": "Invalid provider"})
		return
	}
	dest, err := url.Parse(a.Service.Auth.Config.ConsoleWebURL)
	if err != nil {
		httpserver.WriteJSON(w, 400, object{"error": "OAuth data source process failed"})
		return
	}
	q := r.URL.Query()
	pair := "error=" + url.QueryEscape(cmp.Or(q.Get("error"), "Access denied"))
	if q.Has("code") {
		pair = "code=" + url.QueryEscape(q.Get("code"))
	}
	if dest.RawQuery != "" {
		dest.RawQuery += "&"
	}
	dest.RawQuery += "type=notion&" + strings.ReplaceAll(pair, "+", "%20")
	w.Header().Set("Location", dest.String())
	w.WriteHeader(http.StatusFound)
}
