package transport

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

type debugPayload struct {
	payload
	Draft string `json:"draft_type"`
	Model fields `json:"model_config"`
}

func (a API) consoleChat(w http.ResponseWriter, r *http.Request) {
	var b debugPayload
	if !httpserver.DecodeJSON(w, r, &b, 16<<20) || !validMessage(w, b.payload) {
		return
	}
	if b.Draft != "" && b.Draft != "draft" && b.Draft != "debug_build" || b.Parent != "" && uuid.Validate(b.Parent) != nil {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid draft type or parent message ID.")
		return
	}
	req, stream, err := a.debugRequest(r, b)
	if err != nil {
		reject(w, err)
		return
	}
	a.direct(w, r, req, stream)
}

func (a API) debugRequest(r *http.Request, b debugPayload) (domain.Request, bool, error) {
	ctx := r.Context()
	var req domain.Request
	id, agent := r.PathValue("app"), r.PathValue("agent")
	scene := "app_test_and_run"
	if agent != "" {
		scene = ""
	} else if uuid.Validate(id) != nil {
		return req, false, app.ErrMissing
	}
	sc, err := a.Apps.Authorize(ctx, id, scene, false)
	if err != nil {
		return req, false, err
	}
	sc.Agent = agent
	mode := "agent"
	if agent == "" {
		mode, err = a.Apps.Apps.ConsoleMode(ctx, sc)
		if err != nil {
			return req, false, err
		}
		if mode != "chat" && mode != "agent-chat" && mode != "agent" {
			return req, false, app.ErrMissing
		}
	}
	trace, _, err := httpserver.TraceIDs(r, b.Trace, nil)
	if err != nil {
		return req, false, app.ComposerError(err.Error())
	}
	req.Query, req.Inputs, req.Files, req.Trace = *b.Query, b.Inputs, b.Files, trace
	req.Parent, req.Conversation = b.Parent, strings.TrimSpace(b.Conversation)
	stream, err := responseStream(mode, b.payload)
	if err != nil {
		return req, false, err
	}
	if mode == "agent" {
		target, err := a.Apps.PrepareAgentDebug(ctx, sc, b.Draft == "debug_build", req.Conversation)
		if err != nil {
			return req, false, err
		}
		sc.App, req.Conversation = target.App, target.Conversation
		req.AgentDraft = domain.AgentConfigTarget{Tenant: sc.Tenant, User: sc.Account, Agent: target.Agent, Kind: target.Kind, Version: target.ID}
	} else if len(b.Model) != 0 {
		// The override belongs to this debug turn. Persist only supported chat
		// settings, never arbitrary fields from the surrounding Console payload.
		cfg := fields{"retriever_resource": fields{"enabled": true}}
		for _, k := range []string{"model", "pre_prompt", "prompt_type", "user_input_form", "opening_statement", "suggested_questions", "suggested_questions_after_answer", "chat_prompt_config", "completion_prompt_config", "agent_mode", "file_upload", "dataset_configs", "sensitive_word_avoidance"} {
			if v, ok := b.Model[k]; ok {
				cfg[k] = v
			}
		}
		req.Override, err = json.Marshal(cfg)
		if err != nil {
			return req, false, domain.ErrInvalid
		}
	}
	req.Caller = domain.Caller{Principal: run.Principal{Tenant: sc.Tenant, App: sc.App, User: sc.Account, Role: "account"}, Origin: "debugger", Session: sc.Account, Mode: mode}
	return req, stream, nil
}

// A Console Agent error before the first data event retains its HTTP
// status. Only the server-generated, sanitized failure is relayed.
func writeAgentDebugError(w http.ResponseWriter, body json.RawMessage, req domain.Request) {
	var failure struct {
		httpserver.ErrorResponse
		MessageID string `json:"message_id"`
		Task      string `json:"task_id"`
	}
	if json.Unmarshal(body, &failure) != nil || failure.Status < 400 || failure.Status > 599 {
		httpserver.WriteError(w, 400, "completion_request_error", "Agent App chat failed.")
		return
	}
	failure.Details = fields{"conversation_id": req.Conversation}
	for k, v := range map[string]string{"message_id": failure.MessageID, "task_id": failure.Task, "trace_id": req.Trace} {
		if v != "" {
			failure.Details[k] = v
		}
	}
	httpserver.WriteJSON(w, failure.Status, failure.ErrorResponse)
}
