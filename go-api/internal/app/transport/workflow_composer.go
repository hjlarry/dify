package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) workflowComposerRoutes(mux *http.ServeMux) {
	const path = "/apps/{app}/workflows/draft/nodes/{node}/agent-composer"
	a.callRoutes(mux, path, "app_edit")
	a.handle(mux, "POST", path+"/impact", "", false, a.composerImpact)
	a.handle(mux, "POST", path+"/validate", "", false, a.validateComposer)
}

func (a API) composerImpact(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var input map[string]any
	if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
		return nil
	}
	c, err := domain.ParseAgentComposer(input, false)
	if err != nil {
		return err
	}
	binding, _ := c.Input["binding"].(map[string]any)
	id, _ := binding["current_snapshot_id"].(string)
	result, err := a.Service.Apps.WorkflowAgentImpact(r.Context(), sc, id)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, result)
	return nil
}
