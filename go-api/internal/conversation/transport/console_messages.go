package transport

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) consoleMessageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /console/api/apps/{app}/conversation-variables", a.Required(a.consoleVariables))
	mux.HandleFunc("DELETE /console/api/apps/{app}/chat-conversations/{conversation}", a.Required(a.deleteConsoleConversation))
	mux.HandleFunc("GET /console/api/apps/{app}/agent/logs", a.Required(a.legacyAgentLog))
	mux.HandleFunc("POST /console/api/agent/{agent}/build-chat/finalize", a.Required(a.finalizeBuild))
	for _, base := range []string{"/console/api/apps/{app}", "/console/api/agent/{agent}"} {
		mux.HandleFunc("POST "+base+"/chat-messages", a.Required(a.consoleChat))
		mux.HandleFunc("POST "+base+"/chat-messages/{task}/stop", a.Required(a.consoleStop))
		mux.HandleFunc("POST "+base+"/feedbacks", a.Required(a.consoleFeedback))
		mux.HandleFunc("GET "+base+"/chat-messages", a.Required(a.consoleMessagePage))
		mux.HandleFunc("GET "+base+"/chat-messages/{answer}/suggested-questions", a.Required(a.consoleSuggested))
		mux.HandleFunc("GET "+base+"/messages/{message}", a.Required(a.consoleMessagePage))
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
		err = a.Apps.AgentAccess(ctx, sc, "agent_test_and_run", editing)
		if errors.Is(err, app.ErrForbidden) && r.PathValue("message") != "" {
			err = a.Apps.AgentAccess(ctx, sc, "agent_log_manage", true)
		}
		if err != nil {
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

func (a API) consoleMessagePage(w http.ResponseWriter, r *http.Request) {
	message := r.PathValue("message")
	c, err := a.consoleCaller(r, "app_view_layout", message == "")
	if err != nil {
		reject(w, err)
		return
	}
	ctx := r.Context()
	var conversation, cursor string
	limit := 1
	owner := false
	if message == "" {
		if !c.Valid() {
			httpserver.WriteError(w, 404, "not_found", "App mode does not support chat messages")
			return
		}
		q := r.URL.Query()
		if !q.Has("conversation_id") {
			httpserver.MissingFields(w, "conversation_id")
			return
		}
		conversation, cursor = q.Get("conversation_id"), q.Get("first_id")
		if uuid.Validate(conversation) != nil || cursor != "" && uuid.Validate(cursor) != nil {
			httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid message cursor or conversation.")
			return
		}
		var ok bool
		if limit, ok = number(w, r, "limit", 20, 100); !ok {
			return
		}
	} else if c.Mode == "agent" {
		agent := r.PathValue("agent")
		if agent == "" && a.Apps.Auth.Config.RBACEnabled {
			agent, err = a.Service.Store.MessageAgent(ctx, c)
			if err != nil {
				reject(w, err)
				return
			}
		}
		sc := app.Scope{Tenant: c.Tenant, Account: c.User, Agent: agent}
		owner = agent == "" && a.Apps.Auth.Config.RBACEnabled || a.Apps.AgentAccess(ctx, sc, "agent_log_manage", true) != nil
	}
	result, err := a.Service.ConsoleMessages(ctx, c, conversation, cursor, message, owner, limit)
	if errors.Is(err, domain.ErrFirstMessage) {
		httpserver.WriteError(w, 404, "not_found", "First message not found")
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}

func (a API) consoleStop(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleCaller(r, "", false)
	if err != nil {
		reject(w, err)
		return
	}
	if !c.Valid() {
		httpserver.WriteError(w, 404, "not_found", "App not found")
		return
	}
	a.stop(w, r, c, payload{})
}

func (a API) legacyAgentLog(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleCaller(r, "app_view_layout", false)
	if err != nil {
		reject(w, err)
		return
	}
	if c.Mode != "agent-chat" {
		reject(w, app.ErrConsoleApp)
		return
	}
	q := r.URL.Query()
	for _, key := range []string{"message_id", "conversation_id"} {
		if !q.Has(key) {
			httpserver.MissingFields(w, key)
			return
		}
		if uuid.Validate(q.Get(key)) != nil {
			httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid "+key+".")
			return
		}
	}
	conversation, id := q.Get("conversation_id"), q.Get("message_id")
	result, err := a.Service.LegacyAgentLog(r.Context(), c, conversation, id)
	switch {
	case errors.Is(err, domain.ErrConversation):
		httpserver.WriteError(w, 400, "invalid_param", "Conversation not found: "+conversation)
	case errors.Is(err, domain.ErrMessage):
		httpserver.WriteError(w, 400, "invalid_param", "Message not found: "+id)
	case errors.Is(err, domain.ErrConfig):
		httpserver.WriteError(w, 400, "invalid_param", "App model config not found")
	case err != nil:
		reject(w, err)
	default:
		httpserver.WriteJSON(w, 200, result)
	}
}

func (a API) deleteConsoleConversation(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleCaller(r, "app_edit", true)
	if err != nil {
		reject(w, err)
		return
	}
	if !c.Valid() {
		reject(w, app.ErrConsoleApp)
		return
	}
	a.remove(w, r, c, payload{})
}

func (a API) consoleVariables(w http.ResponseWriter, r *http.Request) {
	c, err := a.consoleCaller(r, "app_create_and_management", false)
	if err != nil {
		reject(w, err)
		return
	}
	if c.Mode != "advanced-chat" {
		reject(w, app.ErrConsoleApp)
		return
	}
	q := r.URL.Query()
	if !q.Has("conversation_id") {
		httpserver.MissingFields(w, "conversation_id")
		return
	}
	id := q.Get("conversation_id")
	if uuid.Validate(id) != nil {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid conversation_id.")
		return
	}
	rows, err := a.Service.Store.ConsoleVariables(r.Context(), c, id)
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, fields{"page": 1, "limit": 100, "total": len(rows), "has_more": false, "data": rows})
}
