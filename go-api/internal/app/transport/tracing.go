package transport

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) tracing(mux *http.ServeMux) {
	a.traceRoute(mux, "GET", "/trace", "app_view_layout", "agent_monitor", a.tracePolicy)
	a.traceRoute(mux, "POST", "/trace", "app_tracing_config", "agent_edit", a.setTracePolicy)
	for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
		a.traceRoute(mux, method, "/trace-config", "app_tracing_config", "agent_edit", a.traceConfig)
	}
	a.traceRoute(mux, "GET", "/trace-capabilities", "app_monitor", "agent_monitor", a.traceCapabilities)
	a.traceRoute(mux, "GET", "/trace-runs", "app_log_and_annotation", "agent_log_manage", a.traceRun)
	a.traceRoute(mux, "POST", "/trace-runs", "app_tracing_config", "agent_edit", a.traceRun)
}

// App and roster Agent routes use different permissions. Check the Agent ID
// before resolving its backing app. Do not materialize workflow-only agents.
func (a API) traceRoute(mux *http.ServeMux, method, suffix, appScene, agentScene string, fn action) {
	appPath, agentPath := "/apps/{app}"+suffix, "/agent/{agent}"+suffix
	if suffix == "/trace-runs" {
		appPath += "/{kind}/{source}"
		agentPath += "/{source}"
		if method == "POST" {
			appPath += "/retry"
			agentPath += "/retry"
		}
	}
	a.handle(mux, method, appPath, "", false, func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		if (method != "GET" || appScene == "app_log_and_annotation") && !canEdit(r) {
			return domain.ErrForbidden
		}
		if a.Service.Auth.Config.RBACEnabled {
			if _, err := a.Service.Authorize(r.Context(), sc.App, appScene, false); err != nil {
				return err
			}
		}
		return fn(w, r, sc)
	})
	a.handle(mux, method, agentPath, "", false, func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		sc.Agent = r.PathValue("agent")
		edit := agentScene == "agent_edit" || agentScene == "agent_log_manage"
		if edit && !canEdit(r) {
			return domain.ErrForbidden
		}
		if err := a.Service.AgentAccess(r.Context(), sc, agentScene, edit); err != nil {
			return err
		}
		app, err := a.Service.Apps.AgentApplication(r.Context(), sc.Tenant, sc.Agent)
		if errors.Is(err, domain.ErrMissing) {
			return domain.ErrAgentMissing
		}
		if err != nil {
			return err
		}
		sc.App = app
		return fn(w, r, sc)
	})
}

func (a API) tracePolicy(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	policy, err := a.Service.Apps.TracePolicy(r.Context(), sc)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, policy)
	return nil
}

func traceProvider(r *http.Request) (string, error) {
	q := r.URL.Query()
	if !q.Has("tracing_provider") {
		return "", identity.Reject(422, "unprocessable_entity", "tracing_provider is required")
	}
	return q.Get("tracing_provider"), nil
}

func (a API) traceCapabilities(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if _, err := a.Service.Apps.TracePolicy(r.Context(), sc); err != nil {
		return err
	}
	provider, err := traceProvider(r)
	if err != nil {
		return err
	}
	caps, err := domain.TraceCapabilities(provider, a.Service.Auth.Config.Trace)
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, caps)
	return nil
}

func (a API) setTracePolicy(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	var body map[string]any
	if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
		return nil
	}
	p, err := domain.ParseTracePolicy(body)
	if err != nil {
		return err
	}
	if err = a.Service.SetTracePolicy(r.Context(), sc, p); err != nil {
		return err
	}
	if sc.Agent != "" {
		httpserver.WriteJSON(w, 200, p)
	} else {
		httpserver.WriteJSON(w, 200, domain.View{"result": "success"})
	}
	return nil
}

func (a API) traceConfig(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	ctx := r.Context()
	switch r.Method {
	case "GET", "DELETE":
		name, err := traceProvider(r)
		if err != nil {
			return err
		}
		if r.Method == "DELETE" {
			if err = a.Service.Apps.DeleteTraceConfig(ctx, sc, name); err != nil {
				return err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil
		}
		config, err := a.Service.Apps.TraceConfig(ctx, sc, name)
		if err != nil {
			return err
		}
		view := domain.View{"has_not_configured": true}
		if config != nil {
			view, err = config.Present()
			if err != nil {
				return err
			}
		}
		httpserver.WriteJSON(w, 200, view)
	case "POST", "PATCH":
		var body map[string]any
		if !httpserver.DecodeJSON(w, r, &body, bodyLimit) {
			return nil
		}
		form, err := domain.ParseTraceForm(body)
		if err != nil {
			return err
		}
		if err = a.Service.SaveTraceConfig(ctx, sc, form, r.Method == "PATCH"); err != nil {
			return err
		}
		status := 200
		if r.Method == "POST" {
			status = 201
		}
		httpserver.WriteJSON(w, status, domain.View{"result": "success"})
	}
	return nil
}

func (a API) traceRun(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	source := domain.TraceSource{Kind: r.PathValue("kind")}
	if sc.Agent != "" {
		source.Kind = "message"
	}
	switch source.Kind {
	case "message", "workflow", "node":
	default:
		return domain.ErrTraceForm
	}
	id, err := uuid.Parse(r.PathValue("source"))
	if err != nil {
		return domain.ErrTraceSource
	}
	source.ID = id.String()
	if q := r.URL.Query(); q.Has("node_execution_id") {
		node, err := uuid.Parse(q.Get("node_execution_id"))
		if err != nil {
			return domain.ErrTraceForm
		}
		source.Node = node.String()
	}
	var status domain.TraceRunStatus
	if r.Method == "POST" {
		var raw any
		if r.ContentLength != 0 && !httpserver.DecodeJSON(w, r, &raw, bodyLimit) {
			return nil
		}
		body, ok := raw.(map[string]any)
		if raw != nil && !ok {
			return domain.ErrTraceForm
		}
		ack := false
		for k, v := range body {
			ack, ok = v.(bool)
			if k != "acknowledge_possible_duplicates" || !ok {
				return domain.ErrTraceForm
			}
		}
		status, err = a.Service.RetryTrace(r.Context(), sc, source, ack)
	} else {
		status, err = a.Service.Apps.TraceRun(r.Context(), sc, source)
	}
	if err != nil {
		return err
	}
	httpserver.WriteJSON(w, 200, status)
	return nil
}
