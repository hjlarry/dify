package transport

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func (a API) openPluginAction(scene string, fn action) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return a.openWorkspace("", func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		setting, err := a.Service.CheckPlugin(r.Context(), sc, scene)
		if err != nil {
			if !errors.Is(err, domain.ErrForbidden) || a.Service.Auth.Config.RBACEnabled {
				return err
			}
			message := fmt.Sprintf("Plugin install setting '%s' is not known to this server.", setting)
			switch setting {
			case "admins":
				message = "Plugin install is limited to admins in this workspace."
			case "noone":
				message = "Plugin install is turned off in this workspace."
			}
			httpserver.WriteError(w, 403, "plugin_install_forbidden", message)
			return nil
		}
		return fn(w, r, sc)
	})
}

func (a API) pluginHints(r *http.Request, sc domain.Scope, task, status string, plugins []string) ([]object, error) {
	hints := []object{}
	switch status {
	case "pending", "running":
		return []object{{"op": "describe.plugin.task", "summary": "Check again until success or failed", "input": object{"workspace_id": sc.Tenant, "task_id": task}, "form": nil}}, nil
	case "failed":
		return hints, nil
	case "success":
		byID, err := a.installedByID(r, sc)
		if err != nil {
			return nil, err
		}
		add := func(op, summary, provider string) {
			if provider != "" {
				hints = append(hints, object{"op": op, "summary": summary, "input": object{"workspace_id": sc.Tenant, "provider": provider}, "form": nil})
			}
		}
		for _, id := range plugins {
			p := byID[id]
			add("describe.model_provider", "Set a credential for the new model provider", p.ModelProvider)
			add("describe.tool_provider", "Set a credential for the new tools", p.ToolProvider)
		}
		return hints, nil
	default:
		return nil, domain.ErrProtocol
	}
}

func (a API) openInstall(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	b, ok := httpserver.ReadOpenBody(w, r, "PluginInstallPayload", bodyLimit)
	if !ok {
		return nil
	}
	var identifiers []string
	if raw, present := b.Take("identifiers", true); present {
		values, ok := raw.([]any)
		switch {
		case !ok:
			b.Reject("identifiers", "list_type", "Input should be a valid list")
		case len(values) == 0:
			b.Reject("identifiers", "too_short", "List should have at least 1 item after validation, not 0")
		default:
			for i, v := range values {
				id, ok := v.(string)
				if !ok {
					b.RejectAt([]any{"identifiers", i}, "string_type", "Input should be a valid string")
					continue
				}
				identifiers = append(identifiers, id)
			}
		}
	}
	if !b.Valid(w) || !a.marketplaceEnabled(w) {
		return nil
	}
	result, err := a.Service.Install(r.Context(), sc, "marketplace", false, usecase.Install{IDs: identifiers})
	if errors.Is(err, domain.ErrForbidden) {
		httpserver.WriteError(w, 403, "plugin_install_forbidden", "Plugin install is not allowed here.")
		return nil
	}
	if err != nil {
		return pluginFailure(w, err)
	}
	id, idOK := result["task_id"].(string)
	done, doneOK := result["all_installed"].(bool)
	if !idOK || !doneOK || !done && id == "" {
		return pluginFailure(w, domain.ErrProtocol)
	}
	status := "pending"
	if done {
		status = "success"
	}
	ids := make([]string, len(identifiers))
	for i, key := range identifiers {
		ids[i], _, _ = strings.Cut(key, ":")
	}
	hints, err := a.pluginHints(r, sc, id, status, ids)
	if err != nil {
		return pluginFailure(w, err)
	}
	httpserver.WriteJSON(w, 200, object{"task_id": id, "all_installed": done, "hints": hints})
	return nil
}

func validTaskStatus(status string) bool {
	switch status {
	case "pending", "running", "success", "failed":
		return true
	}
	return false
}

func (a API) openPluginTask(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	id := r.PathValue("task_id")
	result, err := a.Service.Daemon.Task(r.Context(), sc.Tenant, id)
	if err != nil {
		return pluginFailure(w, err)
	}
	status, _ := result["status"].(string)
	items, ok := result["plugins"].([]any)
	if !ok || result["id"] != id || !validTaskStatus(status) {
		return pluginFailure(w, domain.ErrProtocol)
	}
	ids := make([]string, 0, len(items))
	rows := make([]object, 0, len(items))
	for _, item := range items {
		p, _ := item.(object)
		plugin, _ := p["plugin_id"].(string)
		key, _ := p["plugin_unique_identifier"].(string)
		state, _ := p["status"].(string)
		message, ok := p["message"].(string)
		if plugin == "" || !strings.HasPrefix(key, plugin+":") || !validTaskStatus(state) || !ok {
			return pluginFailure(w, domain.ErrProtocol)
		}
		ids = append(ids, plugin)
		rows = append(rows, object{"plugin_id": plugin, "identifier": key, "status": state, "message": message})
	}
	hints, err := a.pluginHints(r, sc, id, status, ids)
	if err != nil {
		return pluginFailure(w, err)
	}
	httpserver.WriteJSON(w, 200, object{"task_id": id, "status": status, "plugins": rows, "hints": hints})
	return nil
}

func (a API) openUninstall(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	id := r.PathValue("plugin_id")
	removed, err := a.Service.Uninstall(r.Context(), sc, usecase.Uninstall{PluginID: id})
	if errors.Is(err, domain.ErrMissing) {
		httpserver.WriteJSON(w, 404, object{"status": 404, "code": "plugin_not_installed", "message": fmt.Sprintf("Plugin %s is not installed.", id), "hint": "List installed plugins with get.plugin."})
		return nil
	}
	if err != nil {
		return pluginFailure(w, err)
	}
	if !removed {
		return pluginFailure(w, domain.ErrDaemon)
	}
	httpserver.WriteJSON(w, 200, object{"plugin_id": id, "deleted": true})
	return nil
}
