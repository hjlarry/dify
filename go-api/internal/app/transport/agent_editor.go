package transport

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) agentEditor(mux *http.ServeMux) {
	a.callRoutes(mux, "/agent/{agent}/composer", "")
	a.workflowComposerRoutes(mux)
	a.handle(mux, "POST", "/agent/{agent}/features", "", false, a.agentFeatures)
	a.handle(mux, "POST", "/agent/{agent}/publish", "", false, a.publishAgent)
	a.handle(mux, "GET", "/agent/{agent}/versions", "", false, a.agentVersions)
	a.handle(mux, "GET", "/agent/{agent}/versions/{version}", "", false, a.agentVersions)
	a.handle(mux, "POST", "/agent/{agent}/versions/{version}/restore", "", false, a.agentVersions)
	a.handle(mux, "POST", "/agent/{agent}/composer/validate", "", false, a.validateComposer)
	for _, method := range []string{"GET", "PUT"} {
		a.handle(mux, method, "/agent/{agent}/composer", "", false, a.composer)
	}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		a.handle(mux, method, "/agent/{agent}/build-draft", "", false, a.buildDraft)
	}
	a.handle(mux, "POST", "/agent/{agent}/build-draft/apply", "", false, a.applyBuild)
	a.handle(mux, "POST", "/agent/{agent}/build-draft/checkout", "", false, a.buildDraft)
	a.handle(mux, "POST", "/agent/{agent}/debug-conversation/refresh", "", false, a.refreshBuild)
}

func (a API) buildDraft(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	scene := "agent_edit"
	if r.Method == "GET" {
		scene = "agent_preview"
	}
	if err := a.Service.AgentAccess(r.Context(), sc, scene, true); err != nil {
		return err
	}
	var out domain.AgentDraft
	var err error
	switch r.Method {
	case "GET":
		out, err = a.Service.Apps.BuildDraft(r.Context(), sc)
	case "PUT":
		var body map[string]any
		if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
			return nil
		}
		out, err = a.Service.SaveBuild(r.Context(), sc, body)
	case "POST":
		var input struct {
			Force bool `json:"force"`
		}
		if !httpserver.DecodeJSON(w, r, &input, bodyLimit) {
			return nil
		}
		out, err = a.Service.Apps.CheckoutBuild(r.Context(), sc, input.Force)
	case "DELETE":
		if err = a.Service.Apps.DiscardBuild(r.Context(), sc); err != nil {
			return err
		}
		httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
		return nil
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) refreshBuild(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if err := a.Service.AgentAccess(r.Context(), sc, "agent_test_and_run", true); err != nil {
		return err
	}
	id, err := a.Service.Apps.RefreshBuild(r.Context(), sc)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"debug_conversation_id": id, "debug_conversation_has_messages": false, "debug_conversation_message_count": 0})
	return nil
}

func (a API) composer(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	scene := "agent_preview"
	if r.Method == "PUT" {
		scene = "agent_edit"
	}
	ctx := r.Context()
	if err := a.Service.AgentAccess(ctx, sc, scene, r.Method == "PUT"); err != nil {
		return err
	}
	var out domain.View
	var err error
	if r.Method == "GET" {
		out, err = a.Service.Apps.AgentComposer(ctx, sc)
	} else {
		var body map[string]any
		if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
			return nil
		}
		out, err = a.Service.SaveComposer(ctx, sc, body)
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) validateComposer(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if sc.Agent != "" {
		if err := a.Service.AgentAccess(r.Context(), sc, "agent_preview", false); err != nil {
			return err
		}
	}
	var body map[string]any
	if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
		return nil
	}
	report, err := a.Service.ValidateComposer(r.Context(), sc, body)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, report)
	return nil
}

func (a API) agentVersions(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	ctx := r.Context()
	if err := a.Service.AgentAccess(ctx, sc, "agent_release_and_version", r.Method == "POST"); err != nil {
		return err
	}
	id := r.PathValue("version")
	if id != "" {
		parsed, err := uuid.Parse(id)
		if err != nil {
			return domain.ErrAgentVersion
		}
		id = parsed.String()
	}
	var out domain.View
	var err error
	if r.Method == "POST" {
		out, err = a.Service.RestoreAgentVersion(ctx, sc, id)
	} else {
		out, err = a.Service.Apps.AgentVersions(ctx, sc, id)
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) publishAgent(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	ctx := r.Context()
	if err := a.Service.AgentAccess(ctx, sc, "agent_release_and_version", true); err != nil {
		return err
	}
	var in struct {
		Note *string `json:"version_note"`
	}
	if !httpserver.DecodeJSON(w, r, &in, bodyLimit) {
		return nil
	}
	out, err := a.Service.PublishAgent(ctx, sc, in.Note)
	return a.writePublication(w, r, sc, out, err)
}

func (a API) writePublication(w http.ResponseWriter, r *http.Request, sc domain.Scope, out domain.View, err error) error {
	ctx := r.Context()
	var report *domain.CallReport
	if errors.As(err, &report) {
		var f domain.Filter
		_, visibilityErr := a.Service.AgentVisibility(ctx, sc, &f)
		sc.Agent = report.Source
		editable := report.Inline || visibilityErr == nil && f.SeesAgent(report.Source) && a.Service.AgentAccess(ctx, sc, "agent_edit", true) == nil
		status, body := report.Response(f, editable)
		httpserver.WriteJSON(w, status, body)
		return nil
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, out)
	return nil
}

func (a API) applyBuild(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if err := a.Service.AgentAccess(r.Context(), sc, "agent_edit", true); err != nil {
		return err
	}
	draft, err := a.Service.ApplyBuild(r.Context(), sc)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success", "draft": draft.Summary})
	return nil
}

func (a API) agentFeatures(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	sc.Agent = r.PathValue("agent")
	if err := a.Service.AgentAccess(r.Context(), sc, "agent_edit", true); err != nil {
		return err
	}
	var body map[string]any
	if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
		return nil
	}
	fields, err := domain.AgentFeatures(body)
	if err != nil {
		return err
	}
	if err = a.Service.Apps.UpdateAgentFeatures(r.Context(), sc, fields); err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	return nil
}
