package transport

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) triggers(mux *http.ServeMux) {
	view := "app_view_layout"
	if !a.Service.Auth.Config.RBACEnabled {
		view = ""
	}
	a.handle(mux, "GET", "/apps/{app}/workflows/triggers/webhook", view, false, a.webhook)
	a.handle(mux, "GET", "/apps/{app}/triggers", view, false, a.listTriggers)
	a.handle(mux, "POST", "/apps/{app}/trigger-enable", "app_edit", false, a.enableTrigger)
}

func (a API) webhook(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	node := r.URL.Query().Get("node_id")
	if node == "" {
		return domain.ErrInvalid
	}
	hook, err := a.Service.Apps.Webhook(r.Context(), s, node)
	if err != nil {
		return err
	}
	base := strings.TrimRight(a.Service.Auth.Config.TriggerURL, "/") + "/triggers/"
	hook.Public = base + "webhook/" + url.PathEscape(hook.Webhook)
	hook.Debug = base + "webhook-debug/" + url.PathEscape(hook.Webhook)
	httpserver.WriteJSON(w, 200, hook)
	return nil
}

func (a API) triggerIcon(item *domain.TriggerInfo) {
	if item.Kind == "trigger-plugin" {
		item.Icon = a.Service.Auth.Config.ConsoleAPIURL + "/console/api/workspaces/current/tool-provider/builtin/" + item.Provider + "/icon"
	}
}

func (a API) listTriggers(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	items, err := a.Service.Apps.Triggers(r.Context(), s)
	if err != nil {
		return err
	}
	for i := range items {
		a.triggerIcon(&items[i])
	}
	httpserver.WriteJSON(w, 200, map[string]any{"data": items})
	return nil
}

func (a API) enableTrigger(w http.ResponseWriter, r *http.Request, s domain.Scope) error {
	user, ok := identity.Console(r.Context())
	if !ok || user.Role != "owner" && user.Role != "admin" && user.Role != "editor" {
		return domain.ErrForbidden
	}
	var req struct {
		ID      string `json:"trigger_id"`
		Enabled *bool  `json:"enable_trigger"`
	}
	if !httpserver.DecodeJSON(w, r, &req, bodyLimit) {
		return nil
	}
	if req.ID == "" || req.Enabled == nil {
		return domain.ErrInvalid
	}
	item, err := a.Service.Apps.EnableTrigger(r.Context(), s, req.ID, *req.Enabled)
	if err != nil {
		return err
	}
	a.triggerIcon(&item)
	httpserver.WriteJSON(w, 200, item)
	return nil
}
