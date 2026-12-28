package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	apps "github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type ServiceAuth interface {
	Handler(bool, func(*http.Request) (string, error), http.HandlerFunc) http.HandlerFunc
}
type API struct {
	Apps     *apps.Service
	Service  *workflow.Service
	Tokens   ServiceAuth
	Launcher *usecase.Launcher
	Required func(http.HandlerFunc) http.HandlerFunc
}

func (a API) Register(mux *http.ServeMux) {
	a.consoleRoutes(mux)
	mux.HandleFunc("GET /v1/workflows/logs", a.Tokens.Handler(false, nil, a.serviceLogs))
	user := func(r *http.Request) (string, error) { return r.URL.Query().Get("user"), nil }
	mux.HandleFunc("POST /v1/workflows/run", a.withBody(a.run))
	mux.HandleFunc("POST /v1/workflows/{workflow_id}/run", a.withBody(a.run))
	mux.HandleFunc("GET /v1/workflows/run/{run_id}", a.Tokens.Handler(false, nil, a.detail))
	mux.HandleFunc("POST /v1/workflows/tasks/{task_id}/stop", a.withBody(a.stop))
	mux.HandleFunc("GET /v1/workflow/{run_id}/events", a.Tokens.Handler(true, user, a.events))
	mux.HandleFunc("GET /v1/form/human_input/{token}", a.Tokens.Handler(false, nil, a.getForm))
	mux.HandleFunc("POST /v1/form/human_input/{token}", a.withBody(a.postForm))
}

type payload struct {
	User         string          `json:"user"`
	Inputs       engine.Fields   `json:"inputs"`
	Files        []engine.Fields `json:"files"`
	Mode         *string         `json:"response_mode"`
	Trace        any             `json:"trace_id"`
	TraceSession json.RawMessage `json:"trace_session_id"`
	Action       string          `json:"action"`
}

func decodeBody(w http.ResponseWriter, r *http.Request, value any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	dec.UseNumber()
	if dec.Decode(value) != nil || dec.Decode(new(any)) != io.EOF {
		return identity.Reject(400, "bad_request", "Invalid JSON payload.")
	}
	return nil
}

func (a API) withBody(next func(http.ResponseWriter, *http.Request, payload)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body payload
		read := func(r *http.Request) (string, error) {
			err := decodeBody(w, r, &body)
			return body.User, err
		}
		a.Tokens.Handler(true, read, func(w http.ResponseWriter, r *http.Request) { next(w, r, body) })(w, r)
	}
}

func serviceSubject(r *http.Request) (identity.ServiceSubject, domain.Principal) {
	s, _ := identity.Service(r.Context())
	return s, domain.Principal{Tenant: s.TenantID, App: s.AppID, User: s.EndUserID, Role: "end-user"}
}
func workflowMode(w http.ResponseWriter, mode string, allowChat bool) bool {
	if mode == "workflow" || allowChat && mode == "advanced-chat" {
		return true
	}
	httpserver.WriteError(w, 400, "not_workflow_app", "Please check if your app mode matches the right API route.")
	return false
}

var validTrace = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var traceparent = regexp.MustCompile(`^[0-9a-f]{2}-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$`)

func traces(r *http.Request, b payload) (string, string, error) {
	q := r.URL.Query()
	trace := r.Header.Get("X-Trace-Id")
	if trace == "" {
		trace = q.Get("trace_id")
	}
	if trace == "" {
		trace, _ = b.Trace.(string)
	}
	if trace == "" {
		if m := traceparent.FindStringSubmatch(r.Header.Get("traceparent")); m != nil && m[1] != strings.Repeat("0", 32) {
			trace = m[1]
		}
	}
	if !validTrace.MatchString(trace) {
		trace = ""
	}
	var session string
	switch {
	case r.Header.Values("X-Trace-Session-Id") != nil:
		session = r.Header.Get("X-Trace-Session-Id")
	case q.Has("trace_session_id"):
		session = q.Get("trace_session_id")
	case b.TraceSession != nil:
		if string(b.TraceSession) == "null" || json.Unmarshal(b.TraceSession, &session) != nil {
			return "", "", identity.Reject(400, "bad_request", "trace_session_id must be a string.")
		}
	default:
		return trace, "", nil
	}
	session = strings.TrimSpace(session)
	if session == "" || utf8.RuneCountInString(session) > 200 {
		return "", "", identity.Reject(400, "bad_request", "trace_session_id must be 1 to 200 characters after trimming.")
	}
	return trace, session, nil
}

func (a API) run(w http.ResponseWriter, r *http.Request, b payload) {
	sub, p := serviceSubject(r)
	if !workflowMode(w, sub.Mode, false) {
		return
	}
	if b.Inputs == nil {
		httpserver.MissingFields(w, "inputs")
		return
	}
	if b.Mode != nil && *b.Mode != "blocking" && *b.Mode != "streaming" {
		httpserver.WriteError(w, 422, "unprocessable_entity", `[{"type": "literal_error", "loc": ["response_mode"], "msg": "Input should be 'blocking' or 'streaming'"}]`)
		return
	}
	trace, session, err := traces(r, b)
	if err != nil {
		reject(w, err)
		return
	}
	id := r.PathValue("workflow_id")
	if id != "" && uuid.Validate(id) != nil {
		httpserver.WriteError(w, 400, "bad_request", fmt.Sprintf("Invalid workflow_id format: '%s'. ", id))
		return
	}
	e, err := a.Service.Submit(r.Context(), workflow.Request{Target: domain.Target{Principal: p, Workflow: id}, Origin: "service-api", Session: sub.SessionID, Inputs: b.Inputs, Files: b.Files, Trace: trace, TraceSession: session})
	if err != nil {
		if errors.Is(err, domain.ErrNoWorkflow) && id != "" {
			draft, err := a.Service.Runs.IsDraft(r.Context(), p, id)
			switch {
			case err != nil:
				reject(w, err)
			case draft:
				httpserver.WriteError(w, 400, "bad_request", fmt.Sprintf("Cannot use draft workflow version. Workflow ID: %s. Please use a published workflow version or leave workflow_id empty.", id))
			default:
				httpserver.WriteError(w, 404, "not_found", "Workflow not found with id: "+id)
			}
			return
		}
		reject(w, err)
		return
	}
	a.respond(w, r, e, b.Mode != nil && *b.Mode == "streaming")
}

func (a API) respond(w http.ResponseWriter, r *http.Request, e domain.Execution, stream bool) {
	a.Launcher.Start(e.Owner.Run)
	sub := usecase.Subscription{Reader: a.Service.Runs, Principal: e.Owner.Principal(), ID: e.Owner.Run, Origin: e.Origin}
	if stream {
		writeStream(w, r, sub, 0, nil)
		return
	}
	var terminal domain.StreamEvent
	sub.Idle = 24 * time.Hour
	err := sub.Follow(r.Context(), 0, nil, func(event domain.StreamEvent) error { terminal = event; return nil })
	if err != nil {
		reject(w, err)
		return
	}
	result, err := usecase.Blocking(domain.Run{Owner: e.Owner, Task: e.Task}, terminal)
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, http.StatusOK, result)
}

func writeStream(w http.ResponseWriter, r *http.Request, sub usecase.Subscription, cursor int64, initial []domain.StreamEvent) {
	writer, err := sse.NewWriter(w)
	if err != nil {
		reject(w, err)
		return
	}
	err = sub.Follow(r.Context(), cursor, initial, func(ev domain.StreamEvent) error {
		if ev.Kind == "ping" {
			return writer.WritePing()
		}
		return writer.WriteData(ev.Body)
	})
	if err != nil && r.Context().Err() == nil {
		_ = writer.WriteData(engine.Fields{"event": "error", "status": 500, "code": "internal_server_error", "message": "Workflow stream interrupted."})
	}
}

func (a API) events(w http.ResponseWriter, r *http.Request) {
	sub, p := serviceSubject(r)
	if !workflowMode(w, sub.Mode, true) {
		return
	}
	q := r.URL.Query()
	stream := usecase.Subscription{Reader: a.Service.Runs, Principal: p, ID: r.PathValue("run_id"), Origin: "service-api", ContinueOnPause: strings.EqualFold(q.Get("continue_on_pause"), "true")}
	state, initial, err := stream.Snapshot(r.Context(), strings.EqualFold(q.Get("include_state_snapshot"), "true"))
	if err != nil {
		reject(w, err)
		return
	}
	writeStream(w, r, stream, state.Cursor, initial)
}

func (a API) detail(w http.ResponseWriter, r *http.Request) {
	s, _ := serviceSubject(r)
	if !workflowMode(w, s.Mode, true) {
		return
	}
	row, err := a.Service.Runs.AppRun(r.Context(), s.TenantID, s.AppID, r.PathValue("run_id"))
	if err != nil {
		if errors.Is(err, domain.ErrNoRun) {
			httpserver.WriteError(w, 404, "not_found", "Workflow run not found.")
			return
		}
		reject(w, err)
		return
	}
	var failure, finished any
	if row.Error != "" {
		failure = row.Error
	}
	if row.Finished != nil {
		finished = row.Finished.Unix()
	}
	outputs := row.Outputs
	if row.Status == "paused" || len(outputs) == 0 || outputs[0] != '{' {
		outputs = json.RawMessage("{}")
	}
	var inputs any
	if string(row.Inputs) != "null" {
		inputs = string(row.Inputs)
	}
	httpserver.WriteJSON(w, 200, engine.Fields{"id": row.Owner.Run, "workflow_id": row.Owner.Workflow, "status": row.Status, "inputs": inputs, "outputs": outputs,
		"error": failure, "total_steps": row.Steps, "total_tokens": row.Tokens, "created_at": row.Created.Unix(), "finished_at": finished, "elapsed_time": row.Elapsed})
}

func (a API) stop(w http.ResponseWriter, r *http.Request, _ payload) {
	s, p := serviceSubject(r)
	if !workflowMode(w, s.Mode, false) {
		return
	}
	wake, err := a.Service.Runs.SignalStop(r.Context(), p, r.PathValue("task_id"))
	if err != nil && !errors.Is(err, domain.ErrNoRun) {
		reject(w, err)
		return
	}
	a.Launcher.Start(wake)
	httpserver.WriteJSON(w, 200, engine.Fields{"result": "success"})
}

func reject(w http.ResponseWriter, err error) {
	var failure *identity.Rejection
	switch {
	case errors.Is(err, context.Canceled):
		return
	case errors.As(err, &failure):
		httpserver.WriteError(w, failure.Status, failure.Code, failure.Message)
	case errors.Is(err, domain.ErrNoRun):
		httpserver.WriteError(w, 404, "not_found", "Workflow run not found")
	case errors.Is(err, domain.ErrNoWorkflow):
		httpserver.WriteError(w, 400, "invalid_param", "Workflow not published")
	case errors.Is(err, domain.ErrTriggerEntry):
		httpserver.WriteError(w, 403, "trigger_workflow_service_mode_unavailable", domain.ErrTriggerEntry.Error())
	case errors.Is(err, domain.ErrActiveLimit):
		httpserver.WriteError(w, 429, "too_many_requests", "Too many concurrent requests. Please try again later.")
	case errors.Is(err, usecase.ErrPinnedVersion):
		httpserver.WriteError(w, 403, "workflow_version_execution_not_allowed", "Workflow version execution is not available on your current plan. Please upgrade to a paid plan.")
	case errors.Is(err, commercial.ErrQuotaExceeded):
		httpserver.WriteError(w, 429, "rate_limit_error", "Workflow execution quota exceeded.")
	default:
		httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
	}
}
