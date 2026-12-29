package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func configResponse(w http.ResponseWriter, payload any, err error) {
	if err == nil {
		httpserver.WriteJSON(w, 200, payload)
		return
	}
	var rejection *identity.Rejection
	if errors.As(err, &rejection) {
		httpserver.WriteJSON(w, rejection.Status, fields{"code": rejection.Code, "message": rejection.Message})
		return
	}
	agentError(w, err)
}
func (a API) agentConfig(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	target := domain.AgentConfigTarget{Agent: r.PathValue("agent"), Tenant: q.Get("tenant_id"), User: q.Get("user_id"), Version: q.Get("config_version_id"), Kind: q.Get("config_version_kind")}
	c, err := a.Service.Store.AgentConfig(r.Context(), target)
	if err != nil {
		configResponse(w, nil, err)
		return
	}
	switch r.Pattern {
	case "GET /inner/api/agent-config/{agent}/skills/{name}/inspect":
		result, err := a.Service.InspectSkill(r.Context(), c, r.PathValue("name"))
		configResponse(w, result, err)
	case "GET /inner/api/agent-config/{agent}/prompt":
		configResponse(w, fields{"prompt": c.Soul.Prompt.System}, nil)
	default:
		manifest, err := a.Service.ConfigManifest(r.Context(), c)
		configResponse(w, manifest, err)
	}
}

func (a API) agentConfigDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		domain.AgentConfigTarget
		Config struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
		} `json:"config"`
	}
	if !agentPayload(w, r, &req) {
		return
	}
	req.Agent = r.PathValue("agent")
	c, err := a.Service.Store.AgentConfig(r.Context(), req.AgentConfigTarget)
	if err != nil {
		configResponse(w, nil, err)
		return
	}
	result, err := a.Service.ConfigDownload(r.Context(), c, req.Config.Kind, req.Config.Name)
	configResponse(w, result, err)
}

func (a API) agentEditPrompt(w http.ResponseWriter, r *http.Request) {
	var body struct {
		domain.AgentConfigTarget
		Prompt *string `json:"prompt"`
	}
	if !agentPayload(w, r, &body) {
		return
	}
	if body.Prompt == nil || body.User == "" {
		configResponse(w, nil, domain.ErrInvalid)
		return
	}
	body.Agent = r.PathValue("agent")
	c, err := a.Service.Store.EditAgentConfig(r.Context(), body.AgentConfigTarget, domain.AgentConfigEdit{Prompt: body.Prompt})
	configResponse(w, fields{"prompt": c.Soul.Prompt.System}, err)
}

func (a API) agentEditNote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		domain.AgentConfigTarget
		Note *string `json:"note"`
	}
	if !agentPayload(w, r, &body) {
		return
	}
	if body.Note == nil || body.User == "" {
		configResponse(w, nil, domain.ErrInvalid)
		return
	}
	body.Agent = r.PathValue("agent")
	c, err := a.Service.Store.EditAgentConfig(r.Context(), body.AgentConfigTarget, domain.AgentConfigEdit{Note: body.Note})
	configResponse(w, fields{"note": c.Soul.Note}, err)
}

func (a API) agentEditEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		domain.AgentConfigTarget
		EnvText *string `json:"env_text"`
	}
	if !agentPayload(w, r, &body) {
		return
	}
	if body.EnvText == nil || body.User == "" {
		configResponse(w, nil, domain.ErrInvalid)
		return
	}
	body.Agent = r.PathValue("agent")
	c, err := a.Service.Store.EditAgentConfig(r.Context(), body.AgentConfigTarget, domain.AgentConfigEdit{EnvText: body.EnvText})
	configResponse(w, fields{"env_keys": c.Soul.ConfigKeys()}, err)
}

func (a API) agentPush(w http.ResponseWriter, r *http.Request) {
	var body struct {
		domain.AgentConfigTarget
		domain.ConfigPush
	}
	if !agentPayload(w, r, &body) {
		return
	}
	if body.User == "" {
		configResponse(w, nil, domain.ErrInvalid)
		return
	}
	body.Agent = r.PathValue("agent")
	c, err := a.Service.PushAgentConfig(r.Context(), body.AgentConfigTarget, body.ConfigPush)
	if err != nil {
		configResponse(w, nil, err)
		return
	}
	manifest, err := a.Service.ConfigManifest(r.Context(), c)
	configResponse(w, manifest, err)
}
