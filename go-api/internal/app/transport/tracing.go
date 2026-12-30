package transport

import (
	"errors"
	"net/http"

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
}

// App and roster Agent routes use different permissions. Check the Agent ID
// before resolving its backing app. Do not materialize workflow-only agents.
func (a API) traceRoute(mux *http.ServeMux, method, suffix, appScene, agentScene string, fn action) {
	a.handle(mux, method, "/apps/{app}"+suffix, "", false, func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		if method != "GET" && !canEdit(r) {
			return domain.ErrForbidden
		}
		if a.Service.Auth.Config.RBACEnabled {
			if _, err := a.Service.Authorize(r.Context(), sc.App, appScene, false); err != nil {
				return err
			}
		}
		return fn(w, r, sc)
	})
	a.handle(mux, method, "/agent/{agent}"+suffix, "", false, func(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
		sc.Agent = r.PathValue("agent")
		edit := agentScene == "agent_edit"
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
