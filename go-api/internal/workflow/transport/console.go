package transport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

type consoleAction func(http.ResponseWriter, *http.Request, domain.Principal, string)

func (a API) consoleRoutes(mux *http.ServeMux) {
	if a.Required == nil || a.Apps == nil {
		return
	}
	a.editorRoutes(mux)
	a.runRoutes(mux)
	a.variableRoutes(mux)
	a.console(mux, "POST", "/workflows/draft/test-credentials/preflight", "app_test_and_run", a.preflight)
	for _, mode := range []string{"workflow", "advanced-chat"} {
		prefix := ""
		if mode == "advanced-chat" {
			prefix = "/advanced-chat"
		}
		form := prefix + "/workflows/draft/human-input/nodes/{node}/form/"
		a.console(mux, "POST", form+"preview", "app_view_layout", a.previewForm(mode, false))
		a.console(mux, "POST", form+"run", "app_test_and_run", a.previewForm(mode, true))
	}
	for _, kind := range []string{"iteration", "loop"} {
		for _, mode := range []string{"workflow", "advanced-chat"} {
			prefix := ""
			if mode == "advanced-chat" {
				prefix = "/advanced-chat"
			}
			a.console(mux, "POST", prefix+"/workflows/draft/"+kind+"/nodes/{node}/run", "app_test_and_run", a.container(kind, mode))
		}
	}
	mux.HandleFunc("GET /console/api/workflow/{run_id}/pause-details", a.Required(a.pauseDetails))
	mux.HandleFunc("GET /console/api/workflow/{run_id}/events", a.Required(a.accountEvents))
	mux.HandleFunc("GET /console/api/form/human_input/{token}", a.Required(a.consoleForm))
	mux.HandleFunc("POST /console/api/form/human_input/{token}", a.Required(a.consoleForm))
	a.console(mux, "POST", "/workflows/draft/human-input/nodes/{node}/delivery-test", "app_test_and_run", a.testDelivery)
	a.console(mux, "POST", "/workflows/draft/nodes/{node}/run", "app_test_and_run", a.single)
	a.console(mux, "GET", "/workflows/draft/nodes/{node}/last-run", "app_view_layout", a.lastRun)
	if a.Triggers != nil {
		a.console(mux, "POST", "/workflows/draft/trigger/run", "app_test_and_run", a.trigger(false, false))
		a.console(mux, "POST", "/workflows/draft/trigger/run-all", "app_test_and_run", a.trigger(true, false))
		a.console(mux, "POST", "/workflows/draft/nodes/{node}/trigger/run", "app_test_and_run", a.trigger(false, true))
	}
	a.console(mux, "POST", "/workflows/draft/run", "app_test_and_run", a.draft)
	a.console(mux, "POST", "/workflow-runs/tasks/{task_id}/stop", "app_test_and_run", a.consoleStop)
	a.console(mux, "GET", "/workflow-app-logs", "app_log_and_annotation", a.consoleLogs)
}
func (a API) console(mux *http.ServeMux, method, path, permission string, action consoleAction) {
	mux.HandleFunc(method+" /console/api/apps/{app}"+path, a.Required(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("app")
		if uuid.Validate(id) != nil {
			httpserver.WriteError(w, 404, "not_found", "App not found")
			return
		}
		scope, err := a.Apps.Authorize(r.Context(), id, permission, false)
		if err != nil {
			reject(w, err)
			return
		}
		mode, err := a.Service.Runs.AppMode(r.Context(), scope.Tenant, scope.App)
		if errors.Is(err, domain.ErrNoWorkflow) {
			httpserver.WriteError(w, 404, "not_found", "App not found")
			return
		}
		if err != nil {
			reject(w, err)
			return
		}
		action(w, r, domain.Principal{Tenant: scope.Tenant, App: scope.App, Role: "account", User: scope.Account}, mode)
	}))
}

type draftPayload struct {
	Inputs engine.Fields   `json:"inputs"`
	Files  []engine.Fields `json:"files"`
	Query  string          `json:"query"`
}

func draftRequest(w http.ResponseWriter, r *http.Request, p domain.Principal) (workflow.Request, bool) {
	var body draftPayload
	if err := decodeBody(w, r, &body); err != nil {
		reject(w, err)
		return workflow.Request{}, false
	}
	if body.Inputs == nil {
		httpserver.WriteError(w, 400, "invalid_param", "inputs is required")
		return workflow.Request{}, false
	}
	trace, _, _ := traces(r, payload{})
	return workflow.Request{Target: domain.Target{Principal: p, Draft: true}, Origin: "debugger", Inputs: body.Inputs, Files: body.Files, Trace: trace, Query: body.Query}, true
}

func (a API) draft(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, false) {
		return
	}
	req, ok := draftRequest(w, r, p)
	if !ok {
		return
	}
	req.Query = ""
	e, err := a.Service.Submit(r.Context(), req)
	if err != nil {
		rejectDraft(w, err)
		return
	}
	a.respond(w, r, e, true)
}

func rejectDraft(w http.ResponseWriter, err error) {
	if errors.Is(err, domain.ErrNoWorkflow) {
		httpserver.WriteError(w, 400, "invalid_param", "Workflow not initialized")
		return
	}
	reject(w, err)
}

func (a API) consoleStop(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	wake, err := a.Service.Runs.SignalEditorStop(r.Context(), p, r.PathValue("task_id"))
	if err != nil && !errors.Is(err, domain.ErrNoRun) {
		reject(w, err)
		return
	}
	a.Launcher.Start(wake)
	httpserver.WriteJSON(w, 200, engine.Fields{"result": "success"})
}

func (a API) lastRun(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	draft, err := a.Service.Runs.Definition(r.Context(), domain.Target{Principal: p, Draft: true})
	if err != nil {
		rejectDraft(w, err)
		return
	}
	row, err := a.Service.DebugResult(r.Context(), p, draft.ID, r.PathValue("node"), "")
	if errors.Is(err, domain.ErrNoRun) {
		httpserver.WriteError(w, 404, "not_found", "last run not found")
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, row)
}

func (a API) single(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	req, ok := draftRequest(w, r, p)
	if !ok {
		return
	}
	result, err := a.Service.SingleNode(r.Context(), req, r.PathValue("node"))
	if err != nil {
		rejectDraft(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}

func (a API) accountEvents(w http.ResponseWriter, r *http.Request) {
	account, _ := identity.Console(r.Context())
	id := r.PathValue("run_id")
	p, err := a.Service.Runs.AccountRun(r.Context(), account.ID, account.AccountID, id)
	if err != nil {
		reject(w, err)
		return
	}
	q := r.URL.Query()
	include := strings.EqualFold(q.Get("include_state_snapshot"), "true")
	stream := usecase.Subscription{Reader: a.Service, Principal: p, ID: id, Origin: "debugger", ContinueOnPause: strings.EqualFold(q.Get("continue_on_pause"), "true")}
	if include {
		_, err = a.Apps.Authorize(r.Context(), p.App, "app_create_and_management", false)
		stream.NodeDetails = err == nil
	}
	state, initial, err := stream.Snapshot(r.Context(), include)
	if err != nil {
		reject(w, err)
		return
	}
	stream.Chat = state.Chat
	writeStream(w, r, stream, state.Cursor, initial)
}

func (a API) container(kind, expected string) consoleAction {
	return func(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
		if mode != expected {
			httpserver.WriteError(w, 404, "not_found", "App not found")
			return
		}
		req, ok := draftRequest(w, r, p)
		if !ok {
			return
		}
		e, err := a.Service.RunContainer(r.Context(), req, r.PathValue("node"), kind)
		if err != nil {
			rejectDraft(w, err)
			return
		}
		a.respond(w, r, e, true)
	}
}

func (a API) preflight(w http.ResponseWriter, r *http.Request, p domain.Principal, _ string) {
	result, err := a.Service.Preflight(r.Context(), p)
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, result)
}
