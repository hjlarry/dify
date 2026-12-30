package transport

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func enterpriseFilter(q url.Values) (domain.EnterpriseFilter, string) {
	f := domain.EnterpriseFilter{Page: 1, Limit: 20, Search: strings.TrimSpace(q.Get("name")), Modes: q["modes"]}
	if q.Has("page") {
		n, err := httpserver.OpenInteger(q.Get("page"))
		if err != nil || n < 1 || n > 99999 {
			return f, "page"
		}
		f.Page = n
	}
	if q.Has("limit") {
		n, err := httpserver.OpenInteger(q.Get("limit"))
		if err != nil || n < 1 || n > 100 {
			return f, "limit"
		}
		f.Limit = n
	}
	for _, raw := range q["workspace_ids"] {
		id, err := uuid.Parse(raw)
		if err != nil {
			return f, "workspace_ids"
		}
		f.Workspaces = append(f.Workspaces, id.String())
	}
	for _, mode := range f.Modes {
		switch mode {
		case "workflow", "advanced-chat", "chat", "agent-chat", "agent":
		default:
			return f, "modes"
		}
	}
	if utf8.RuneCountInString(f.Search) > 255 || strings.ContainsRune(f.Search, 0) {
		return f, "name"
	}
	by, order := "created_at", "desc"
	if q.Has("sort_by") {
		by = q.Get("sort_by")
		if by != "created_at" && by != "name" {
			return f, "sort_by"
		}
	}
	if q.Has("sort_order") {
		order = q.Get("sort_order")
		if order != "desc" && order != "asc" {
			return f, "sort_order"
		}
	}
	f.Ordering = by + "." + order
	return f, ""
}

func (a API) innerApps(w http.ResponseWriter, r *http.Request) {
	f, bad := enterpriseFilter(r.URL.Query())
	if bad != "" {
		httpserver.WriteError(w, 400, "bad_request", "Invalid enterprise app list parameter: "+bad)
		return
	}
	page, err := a.Service.Apps.EnterpriseApps(r.Context(), f)
	if err != nil {
		httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
		return
	}
	httpserver.WriteJSON(w, 200, page)
}

func (a API) innerApp(w http.ResponseWriter, r *http.Request) {
	raw := r.PathValue("app")
	id, err := uuid.Parse(raw)
	if err != nil || len(raw) != 36 {
		http.NotFound(w, r)
		return
	}
	cfg := a.Service.Auth.Config
	endpoints := domain.EnterpriseEndpoints{Webhook: strings.TrimRight(cfg.TriggerURL, "/") + "/triggers/webhook/"}
	if web := strings.TrimRight(cfg.Console.AppWebURL, "/"); web != "" {
		endpoints.Web = &web
	}
	if base := strings.TrimSpace(cfg.Console.ServiceAPIURL); base != "" {
		u, err := url.Parse(base)
		if err != nil {
			httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
			return
		}
		u.Path = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1"), "/") + "/v1"
		api := u.String()
		endpoints.API = &api
	}
	item, err := a.Service.Apps.EnterpriseApp(r.Context(), id.String(), endpoints)
	if errors.Is(err, domain.ErrMissing) {
		httpserver.WriteJSON(w, 404, domain.View{"message": "app not found"})
		return
	}
	if err != nil {
		httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
		return
	}
	httpserver.WriteJSON(w, 200, item)
}
