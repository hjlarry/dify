package transport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func promptTemplates(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var missing []string
	for _, k := range []string{"app_mode", "model_mode", "model_name"} {
		if !q.Has(k) {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return
	}
	httpserver.WriteJSON(w, 200, domain.AdvancedPrompt(q.Get("app_mode"), q.Get("model_mode"), !q.Has("has_context") || q.Get("has_context") == "true"))
}

func (a API) consoleConfigRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /console/api/app/prompt-templates", a.Required(promptTemplates))
	for _, path := range []string{"/console/api/agent/{agent}/config", "/console/api/apps/{app}/agent/config"} {
		a.configReads(mux, path)
		a.configWrites(mux, path)
		for _, part := range []string{"/manifest", "/files", "/skills"} {
			mux.HandleFunc("GET "+path+part, a.Required(a.consoleManifest))
		}
	}
}

func (a API) configTarget(r *http.Request) (domain.AgentConfigTarget, error) {
	var t domain.AgentConfigTarget
	ctx := r.Context()
	query := r.URL.Query()
	workflow, agent := r.PathValue("app"), r.PathValue("agent")
	write := r.Method != http.MethodGet
	scene := ""
	if workflow != "" {
		if uuid.Validate(workflow) != nil {
			return t, app.ErrMissing
		}
		if write {
			scene = "app_edit"
		}
	}
	sc, err := a.Apps.Authorize(ctx, workflow, scene, false)
	if err != nil {
		return t, err
	}
	if agent != "" {
		sc.Agent = agent
		scene = "agent_preview"
		if write {
			scene = "agent_edit"
		}
		if err = a.Apps.AgentAccess(ctx, sc, scene, write); err != nil {
			return t, err
		}
	}
	draft := query.Get("draft_type")
	if query.Has("draft_type") && draft != "draft" && draft != "debug_build" {
		return t, domain.ErrInvalid
	}
	selection := app.ConfigSelection{Node: query.Get("node_id"), Version: query.Get("version_id"), Build: draft == "debug_build", Write: write}
	if selection.Version != "" && uuid.Validate(selection.Version) != nil {
		return t, domain.ErrConfigVersion
	}
	v, err := a.Apps.Apps.SelectAgentConfig(ctx, sc, selection)
	if errors.Is(err, app.ErrAgentVersion) {
		return t, domain.ErrConfigVersion
	}
	if err != nil {
		return t, err
	}
	return domain.AgentConfigTarget{Tenant: sc.Tenant, User: sc.Account, Agent: v.Agent, Kind: v.Kind, Version: v.ID}, nil
}

func (a API) consoleConfig(r *http.Request) (domain.AgentConfig, error) {
	t, err := a.configTarget(r)
	if err != nil {
		return domain.AgentConfig{}, err
	}
	return a.Service.Store.AgentConfig(r.Context(), t)
}

func (a API) consoleManifest(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleConfig(r)
	if err != nil {
		reject(w, err)
		return
	}
	var data fields
	if strings.HasSuffix(r.URL.Path, "/files") {
		data = c.Manifest()
	} else {
		data, err = a.Service.ConfigManifest(r.Context(), c)
		if err != nil {
			reject(w, err)
			return
		}
	}
	if !strings.HasSuffix(r.URL.Path, "/manifest") {
		group := "skills"
		if strings.HasSuffix(r.URL.Path, "/files") {
			group = "files"
		}
		data = fields{"agent_id": c.Agent, "config_version": data["config_version"], "items": data[group].(fields)["items"]}
	}
	httpserver.WriteJSON(w, 200, data)
}
