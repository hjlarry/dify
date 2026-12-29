package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) workflowComposerRoutes(mux *http.ServeMux) {
	const path = "/apps/{app}/workflows/draft/nodes/{node}/agent-composer"
	a.callRoutes(mux, path, "app_edit")
	a.handle(mux, "GET", path, "", false, a.workflowComposer)
	a.handle(mux, "PUT", path, "app_edit", false, a.saveWorkflowComposer)
	a.handle(mux, "POST", path+"/save-to-roster", "app_edit", false, a.saveWorkflowComposer)
	a.handle(mux, "POST", path+"/copy-from-roster", "app_edit", false, a.copyRosterToNode)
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

func (a API) workflowComposer(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	snapshot := r.URL.Query().Get("snapshot_id")
	if snapshot != "" {
		id, err := uuid.Parse(snapshot)
		if err != nil {
			return domain.ErrAgentVersion
		}
		snapshot = id.String()
	}
	out, err := a.Service.Apps.WorkflowComposer(r.Context(), sc, r.PathValue("node"), snapshot)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) copyRosterToNode(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var in domain.NodeCopy
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	if in.Source == "" || utf8.RuneCountInString(in.Source) > 255 || utf8.RuneCountInString(in.Version) > 255 || utf8.RuneCountInString(in.Key) > 255 {
		return domain.ErrInvalid
	}
	out, err := a.Service.Apps.CopyRosterToNode(r.Context(), sc, r.PathValue("node"), in)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) saveWorkflowComposer(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if r.Method == http.MethodPost {
		if err := a.Service.AgentAccess(r.Context(), sc, "agent_create", true); err != nil {
			return err
		}
	}
	var input map[string]any
	if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
		return nil
	}
	out, err := a.Service.SaveWorkflowComposer(r.Context(), sc, r.PathValue("node"), input)
	return a.writePublication(w, r, sc, out, err)
}

func (a API) workflowCallChecklist(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	checks, err := a.Service.Apps.WorkflowCallChecklist(r.Context(), sc)
	if err != nil {
		return err
	}
	result := checks.Project(a.Service.WorkflowCallAccess(r.Context(), sc, checks))
	httpserver.WriteJSON(w, 200, result)
	return nil
}
