package transport

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/conversation"
	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) sandboxRoutes(mux *http.ServeMux) {
	const personal = "/console/api/agent/{agent}/sandbox"
	const workflow = "/console/api/apps/{app}/workflow-runs/{run}/agent-nodes/{node}/sandbox"
	mux.HandleFunc("GET "+personal, a.Required(a.sandbox("info")))
	for _, base := range []string{personal, workflow} {
		mux.HandleFunc("GET "+base+"/files", a.Required(a.sandbox("list")))
		mux.HandleFunc("GET "+base+"/files/read", a.Required(a.sandbox("read")))
		mux.HandleFunc("POST "+base+"/files/download", a.Required(a.sandbox("download")))
	}
}

func (a API) sandboxCaller(r *http.Request) (domain.SandboxCaller, error) {
	ctx := r.Context()
	c := domain.SandboxCaller{Agent: r.PathValue("agent"), Run: r.PathValue("run"), Node: r.PathValue("node")}
	id, scene := r.PathValue("app"), ""
	if c.Agent == "" {
		if uuid.Validate(id) != nil || uuid.Validate(c.Run) != nil {
			return c, app.ErrMissing
		}
		if a.Apps.Auth.Config.RBACEnabled {
			scene = "app_view_layout"
		}
	}
	sc, err := a.Apps.Authorize(ctx, id, scene, false)
	if err != nil {
		return c, err
	}
	if c.Agent != "" {
		sc.Agent = c.Agent
		scene = "agent_preview"
		if r.Method == "POST" {
			scene = "agent_edit"
		}
		if err = a.Apps.AgentAccess(ctx, sc, scene, false); err != nil {
			return c, err
		}
		sc.App, err = a.Apps.Apps.AgentRuntimeApplication(ctx, sc.Tenant, c.Agent)
	} else {
		var mode string
		mode, err = a.Apps.Apps.ConsoleMode(ctx, sc)
		if err == nil && mode != "workflow" && mode != "advanced-chat" {
			err = app.ErrMissing
		}
	}
	c.Principal = run.Principal{Tenant: sc.Tenant, App: sc.App, User: sc.Account, Role: "account"}
	return c, err
}

func (a API) sandbox(op string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := a.sandboxCaller(r)
		if err != nil {
			reject(w, err)
			return
		}
		var args struct {
			Path      string `json:"path"`
			Type      string `json:"caller_type"`
			ID        string `json:"caller_id"`
			Execution string `json:"node_execution_id"`
		}
		if op == "download" {
			if !httpserver.DecodeJSON(w, r, &args, 1<<20) {
				return
			}
		} else {
			q := r.URL.Query()
			args.Path, args.Type, args.ID, args.Execution = q.Get("path"), q.Get("caller_type"), q.Get("caller_id"), q.Get("node_execution_id")
			if !q.Has("path") && op == "list" {
				args.Path = "."
			}
		}
		var validCaller bool
		if c.Agent != "" {
			c.CallerType, c.CallerID = args.Type, args.ID
			validCaller = c.CallerID != "" && (c.CallerType == "conversation" || c.CallerType == "build_draft")
		} else {
			c.Execution = args.Execution
			validCaller = c.Execution != ""
		}
		if !validCaller || (op == "read" || op == "download") && args.Path == "" {
			httpserver.WriteError(w, 422, "unprocessable_entity", "A valid sandbox caller and file path are required.")
			return
		}
		data, err := a.Service.InspectSandbox(r.Context(), c, op, args.Path)
		var failure *run.AgentBackendFailure
		switch {
		case err == nil:
			httpserver.WriteJSON(w, 200, data)
		case errors.Is(err, run.ErrAgentBinding):
			msg := "this caller has no active Agent Workspace Binding"
			if c.Run != "" {
				msg = "this Workflow Agent node execution has no active Workspace Binding"
			}
			httpserver.WriteError(w, 404, "no_active_binding", msg)
		case errors.Is(err, conversation.ErrNoInspector):
			httpserver.WriteError(w, 503, "inspector_unavailable", err.Error())
		case errors.Is(err, conversation.ErrSandboxDownload):
			httpserver.WriteError(w, 502, "binding_file_download_unavailable", err.Error())
		case errors.As(err, &failure):
			httpserver.WriteError(w, failure.Status, failure.Code, failure.Message)
		case errors.Is(err, context.DeadlineExceeded), errors.Is(err, run.ErrAgentUnavailable), errors.Is(err, run.ErrAgentRequest):
			httpserver.WriteError(w, 502, "agent_backend_unreachable", "Agent backend is unreachable.")
		default:
			reject(w, err)
		}
	}
}
