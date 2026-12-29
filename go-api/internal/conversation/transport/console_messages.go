package transport

import (
	"net/http"

	"github.com/google/uuid"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) consoleMessageRoutes(mux *http.ServeMux) {
	for _, base := range []string{"/console/api/apps/{app}", "/console/api/agent/{agent}"} {
		mux.HandleFunc("POST "+base+"/feedbacks", a.Required(a.consoleFeedback))
	}
}

// A roster or inline Agent can have a hidden runtime app. Access through
// the Agent address must be admitted against that Agent, never its app.
func (a API) consoleCaller(r *http.Request, scene string, editing bool) (domain.Caller, error) {
	var c domain.Caller
	ctx := r.Context()
	id, agent := r.PathValue("app"), r.PathValue("agent")
	if id != "" && uuid.Validate(id) != nil {
		return c, app.ErrConsoleApp
	}
	if agent != "" || !editing && !a.Apps.Auth.Config.RBACEnabled {
		scene = ""
	}
	sc, err := a.Apps.Authorize(ctx, id, scene, false)
	if err != nil {
		return c, err
	}
	if agent != "" {
		sc.Agent = agent
		if err = a.Apps.AgentAccess(ctx, sc, "agent_test_and_run", editing); err != nil {
			return c, err
		}
		sc.App, err = a.Apps.Apps.AgentRuntimeApplication(ctx, sc.Tenant, sc.Agent)
		c.Mode = "agent"
	} else {
		c.Mode, err = a.Apps.Apps.ConsoleMode(ctx, sc)
	}
	if err != nil {
		return c, err
	}
	c.Principal = run.Principal{Tenant: sc.Tenant, App: sc.App, User: sc.Account, Role: "account"}
	c.Origin = "debugger"
	return c, nil
}

func (a API) consoleFeedback(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleCaller(r, "", false)
	if err != nil {
		reject(w, err)
		return
	}
	var body fields
	if !httpserver.DecodeJSON(w, r, &body, 1<<20) {
		return
	}
	id, _ := body["message_id"].(string)
	rating, rOK := body["rating"].(string)
	content, cOK := body["content"].(string)
	if uuid.Validate(id) != nil || body["rating"] != nil && !rOK || body["content"] != nil && !cOK {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid feedback.")
		return
	}
	var score, text *string
	if rOK {
		score = &rating
	}
	if cOK {
		text = &content
	}
	feedbackResult(w, a.Service.Store.ConsoleFeedback(r.Context(), c, id, score, text))
}
