package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/conversation/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type ServiceAuth interface {
	Handler(bool, func(*http.Request) (string, error), http.HandlerFunc) http.HandlerFunc
}

type API struct {
	InnerKey    string
	PluginUsers identity.PluginUsers
	Service     *conversation.Service
	Tokens      ServiceAuth
	Apps        *apps.Service
	Required    func(http.HandlerFunc) http.HandlerFunc
	WebRequired func(http.HandlerFunc) http.HandlerFunc
	Launcher    *execution.Launcher
}

type fields = map[string]any
type payload struct {
	ConnectionRevision *string         `json:"connection_revision"`
	Connections        json.RawMessage `json:"connections"`
	Value              json.RawMessage `json:"value"`
	Rating             *string         `json:"rating"`
	Content            *string         `json:"content"`
	Name               string          `json:"name"`
	Automatic          bool            `json:"auto_generate"`
	User               string          `json:"user"`
	Inputs             fields          `json:"inputs"`
	Query              *string         `json:"query"`
	Mode               *string         `json:"response_mode"`
	Files              []fields        `json:"files"`
	Conversation       string          `json:"conversation_id"`
	Parent             string          `json:"parent_message_id"`
	Workflow           string          `json:"workflow_id"`
	Trace              any             `json:"trace_id"`
	TraceSession       json.RawMessage `json:"trace_session_id"`
	AutoName           *bool           `json:"auto_generate_name"`
}

func (a API) Register(mux *http.ServeMux) {
	if a.WebRequired != nil {
		a.RegisterWeb(mux)
	}
	a.agentCallbacks(mux)
	a.pluginCallbacks(mux)
	a.conversationRoutes(mux)
	mux.HandleFunc("GET /v1/messages", a.query(a.messages))
	mux.HandleFunc("GET /v1/messages/{answer}/suggested", a.query(a.suggested))
	mux.HandleFunc("POST /v1/messages/{message}/feedbacks", a.withBody(a.feedback))
	mux.HandleFunc("GET /v1/app/feedbacks", a.Tokens.Handler(false, nil, a.feedbacks))
	mux.HandleFunc("POST /v1/chat-messages", a.withBody(a.chat))
	mux.HandleFunc("POST /v1/chat-messages/{task}/stop", a.withBody(a.stop))
	if a.Required != nil && a.Apps != nil {
		a.consoleConfigRoutes(mux)
		a.consoleMessageRoutes(mux)
		a.sandboxRoutes(mux)
		mux.HandleFunc("POST /console/api/apps/{app}/advanced-chat/workflows/draft/run", a.Required(a.draft))
		mux.HandleFunc("POST /console/api/apps/{app}/advanced-chat/workflows/draft/conversations/workspaces/retire", a.Required(a.retireDraftWorkspaces))
	}
}

func subject(r *http.Request) domain.Caller {
	sub, _ := identity.Service(r.Context())
	return domain.Caller{Principal: run.Principal{Tenant: sub.TenantID, App: sub.AppID, User: sub.EndUserID, Role: "end-user"}, Session: sub.SessionID, Mode: sub.Mode, Origin: "service-api"}
}

type action func(http.ResponseWriter, *http.Request, domain.Caller, payload)

func (a API) withBody(next action) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b payload
		input := func(r *http.Request) (string, error) {
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
			dec.UseNumber()
			if dec.Decode(&b) != nil || dec.Decode(new(any)) != io.EOF {
				return "", identity.Reject(400, "bad_request", "Invalid JSON payload.")
			}
			return b.User, nil
		}
		a.Tokens.Handler(true, input, func(w http.ResponseWriter, r *http.Request) {
			next(w, r, subject(r), b)
		})(w, r)
	}
}

func chatMode(w http.ResponseWriter, c domain.Caller) bool {
	return c.Mode == "agent" || legacyChatMode(w, c)
}

func legacyChatMode(w http.ResponseWriter, c domain.Caller) bool {
	switch c.Mode {
	case "advanced-chat", "chat", "agent-chat":
		return true
	}
	httpserver.WriteError(w, 400, "not_chat_app", "Please check if your app mode matches the right API route.")
	return false
}

func (a API) draftCaller(w http.ResponseWriter, r *http.Request) (domain.Caller, bool) {
	id := r.PathValue("app")
	if uuid.Validate(id) != nil {
		httpserver.WriteError(w, 404, "not_found", "App not found")
		return domain.Caller{}, false
	}
	scope, err := a.Apps.Authorize(r.Context(), id, "app_test_and_run", false)
	if err != nil {
		reject(w, err)
		return domain.Caller{}, false
	}
	mode, err := a.Apps.Apps.ConsoleMode(r.Context(), scope)
	if err != nil || mode != "advanced-chat" {
		httpserver.WriteError(w, 404, "not_found", "App not found")
		return domain.Caller{}, false
	}
	return domain.Caller{Principal: run.Principal{Tenant: scope.Tenant, App: id, User: scope.Account, Role: "account"}, Session: scope.Account, Mode: mode, Origin: "debugger"}, true
}

func (a API) retireDraftWorkspaces(w http.ResponseWriter, r *http.Request) {
	c, ok := a.draftCaller(w, r)
	if !ok {
		return
	}
	if err := a.Service.Store.RetireChatflowDebug(r.Context(), c); err != nil {
		reject(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a API) draft(w http.ResponseWriter, r *http.Request) {
	c, ok := a.draftCaller(w, r)
	if !ok {
		return
	}
	var b payload
	if !httpserver.DecodeJSON(w, r, &b, 16<<20) {
		return
	}
	b.Workflow, b.Mode, b.TraceSession = "", nil, nil
	if b.Inputs == nil {
		b.Inputs = fields{}
	}
	a.chat(w, r, c, b)
}

func (a API) chat(w http.ResponseWriter, r *http.Request, c domain.Caller, b payload) {
	if !chatMode(w, c) {
		return
	}
	if !validMessage(w, b) {
		return
	}
	stream, err := responseStream(c.Mode, b)
	if err != nil {
		reject(w, err)
		return
	}
	stream = stream || c.Origin == "debugger"
	if c.Mode == "advanced-chat" && b.Workflow != "" && uuid.Validate(b.Workflow) != nil {
		httpserver.WriteError(w, 400, "bad_request", fmt.Sprintf("Invalid workflow_id format: '%s'. ", b.Workflow))
		return
	}
	trace, session, err := httpserver.TraceIDs(r, b.Trace, b.TraceSession)
	if err != nil {
		httpserver.WriteError(w, 400, "bad_request", err.Error())
		return
	}
	req := domain.Request{Caller: c, Query: *b.Query, Inputs: b.Inputs, Files: b.Files, Workflow: b.Workflow, Conversation: b.Conversation, Parent: b.Parent, Trace: trace, TraceSession: session,
		AutoName: b.AutoName == nil || *b.AutoName}
	if c.Origin == "web-app" && c.Mode == "advanced-chat" {
		req.Connections = connection.RunInput{Revision: b.ConnectionRevision, Connections: b.Connections}
	}
	a.generate(w, r, req, stream)
}

func responseStream(mode string, b payload) (bool, error) {
	if mode == "agent" {
		if b.Mode != nil && *b.Mode == "blocking" {
			return false, identity.Reject(400, "bad_request", "Agent App only supports streaming response mode.")
		}
		return true, nil
	}
	return b.Mode != nil && *b.Mode == "streaming", nil
}

func validMessage(w http.ResponseWriter, b payload) bool {
	var missing []string
	if b.Inputs == nil {
		missing = append(missing, "inputs")
	}
	if b.Query == nil {
		missing = append(missing, "query")
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return false
	}
	if b.Mode != nil && *b.Mode != "streaming" && *b.Mode != "blocking" {
		httpserver.WriteError(w, 422, "unprocessable_entity", `[{"type": "literal_error", "loc": ["response_mode"], "msg": "Input should be 'blocking' or 'streaming'"}]`)
		return false
	}
	if strings.TrimSpace(b.Conversation) != "" && uuid.Validate(strings.TrimSpace(b.Conversation)) != nil {
		httpserver.WriteError(w, 422, "unprocessable_entity", `[{"type": "value_error", "loc": ["conversation_id"], "msg": "Invalid conversation_id format"}]`)
		return false
	}
	return true
}

func (a API) generate(w http.ResponseWriter, r *http.Request, req domain.Request, stream bool) {
	if req.Mode != "advanced-chat" {
		a.direct(w, r, req, stream)
		return
	}
	ctx := r.Context()
	t, err := a.Service.Chatflow(ctx, req)
	if err != nil {
		if errors.Is(err, run.ErrNoWorkflow) && req.Workflow != "" {
			draft, err := a.Service.Workflows.Runs.IsDraft(ctx, req.Principal, req.Workflow)
			switch {
			case err != nil:
				reject(w, err)
			case draft:
				httpserver.WriteError(w, 400, "bad_request", fmt.Sprintf("Cannot use draft workflow version. Workflow ID: %s. Please use a published workflow version or leave workflow_id empty.", req.Workflow))
			default:
				httpserver.WriteError(w, 404, "not_found", "Workflow not found with id: "+req.Workflow)
			}
			return
		}
		reject(w, err)
		return
	}
	a.Launcher.Start(t.Run)
	if req.AutoName && t.Fresh && t.Origin != "debugger" {
		a.Service.AutoName(t)
	}
	if !stream {
		response, err := a.Service.FollowChatflow(ctx, t, nil)
		if err != nil {
			reject(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, response)
		return
	}
	writer, err := sse.NewWriter(w)
	if err != nil {
		reject(w, err)
		return
	}
	_, err = a.Service.FollowChatflow(ctx, t, func(kind string, b json.RawMessage) error {
		if kind == "ping" {
			return writer.WritePing()
		}
		return writer.WriteData(b)
	})
	if err != nil && ctx.Err() == nil {
		_ = writer.WriteData(fields{"event": "error", "status": 500, "code": "internal_server_error", "message": "Chat stream interrupted."})
	}
}

func (a API) stop(w http.ResponseWriter, r *http.Request, c domain.Caller, _ payload) {
	if !chatMode(w, c) {
		return
	}
	task := r.PathValue("task")
	if c.Mode != "advanced-chat" {
		a.stopDirect(w, r, c)
		return
	}
	if uuid.Validate(task) == nil {
		wake, err := a.Service.Workflows.Runs.SignalStop(r.Context(), c.Principal, task)
		if err != nil && !errors.Is(err, run.ErrNoRun) {
			reject(w, err)
			return
		}
		a.Launcher.Start(wake)
	}
	httpserver.WriteJSON(w, 200, fields{"result": "success"})
}

func reject(w http.ResponseWriter, err error) {
	if failure, details := apps.ConnectionFailure(err); failure != nil {
		httpserver.WriteJSON(w, failure.Status, httpserver.ErrorResponse{Status: failure.Status, Code: failure.Code, Message: failure.Message, Details: details})
		return
	}

	var readiness *workflow.TestNotReady
	if errors.As(err, &readiness) {
		httpserver.WriteJSON(w, 400, httpserver.ErrorResponse{Status: 400, Code: "test_credentials_not_ready", Message: readiness.Error(), Details: readiness.Details()})
		return
	}
	switch {
	case errors.Is(err, context.Canceled):
		return
	case errors.Is(err, domain.ErrConversation), errors.Is(err, domain.ErrMessage), errors.Is(err, domain.ErrFirstMessage), errors.Is(err, domain.ErrParent):
		httpserver.WriteError(w, 404, "not_found", err.Error())
	case errors.Is(err, domain.ErrConfig):
		httpserver.WriteError(w, 400, "app_unavailable", err.Error())
	case errors.Is(err, domain.ErrCompleted):
		httpserver.WriteError(w, 400, "conversation_completed", "The conversation has ended. Please start a new conversation.")
	case errors.Is(err, domain.ErrChanged):
		httpserver.WriteError(w, 409, "conflict", domain.ErrChanged.Error())
	case errors.Is(err, domain.ErrFile), errors.Is(err, domain.ErrInvalid):
		httpserver.WriteError(w, 400, "invalid_param", err.Error())
	default:
		failure := execution.Failure(err)
		httpserver.WriteError(w, failure.Status, failure.Code, failure.Message)
	}
}

// Open SSE lazily so credential, input and admission failures retain their
// HTTP status. Once the generation starts, its terminal error is an SSE event.
func (a API) direct(w http.ResponseWriter, r *http.Request, req domain.Request, stream bool) {
	var writer *sse.Writer
	var pending int
	var emit usecase.Emit
	if stream {
		emit = func(kind string, b json.RawMessage) error {
			if writer == nil {
				if req.Mode == "agent" && req.Origin == "debugger" {
					switch kind {
					case "ping":
						pending++
						return nil
					case "error":
						writeAgentDebugError(w, b, req)
						return nil
					}
				}
				var err error
				writer, err = sse.NewWriter(w)
				if err != nil {
					return err
				}
				for range pending {
					if err = writer.WritePing(); err != nil {
						return err
					}
				}
			}
			if kind == "ping" {
				return writer.WritePing()
			}
			return writer.WriteData(b)
		}
	}
	result, err := a.Service.Generate(r.Context(), req, emit)
	if err != nil {
		if writer == nil {
			reject(w, err)
		}
		return
	}
	if !stream {
		httpserver.WriteJSON(w, 200, result)
	}
}

func (a API) stopDirect(w http.ResponseWriter, r *http.Request, c domain.Caller) {
	task := r.PathValue("task")
	if id, err := uuid.Parse(task); err == nil {
		if err := a.Service.StopTask(r.Context(), c, id.String()); err != nil {
			reject(w, err)
			return
		}
	}
	httpserver.WriteJSON(w, 200, fields{"result": "success"})
}
