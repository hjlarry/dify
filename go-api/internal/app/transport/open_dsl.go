package transport

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) openExport(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	b := httpserver.OpenQuery(r)
	secret := b.BoolDefault("include_secret", false)
	version := ""
	if raw := b.String("workflow_id", false, 0); raw != nil {
		id, err := uuid.Parse(*raw)
		if err != nil {
			b.Reject("workflow_id", "value_error", "Value error, must be a valid UUID")
		} else {
			version = id.String()
		}
	}
	if !b.ValidFields(w) {
		return nil
	}
	data, hash, err := a.Service.ExportForEdit(r.Context(), scope, version, secret)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, domain.View{"data": string(data), "draft_hash": hash})
	return nil
}

func (a API) openDependencies(w http.ResponseWriter, r *http.Request, scope domain.Scope) error {
	list, err := a.Service.MissingDependencies(r.Context(), scope)
	if err != nil {
		return err
	}
	var ids []string
	for _, dep := range list {
		if dep["type"] != "marketplace" {
			continue
		}
		value, _ := dep["value"].(map[string]any)
		if id, _ := value["marketplace_plugin_unique_identifier"].(string); id != "" {
			ids = append(ids, id)
		}
	}
	hints := []domain.View{}
	if len(ids) > 0 {
		hints = append(hints, domain.View{"summary": "Install the missing marketplace plugins", "op": "install.plugin",
			"input": domain.View{"workspace_id": scope.Tenant, "identifiers": ids}, "form": nil})
	}
	httpserver.WriteJSON(w, 200, domain.View{"leaked_dependencies": list, "hints": hints})
	return nil
}
