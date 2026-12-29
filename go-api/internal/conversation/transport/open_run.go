package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func auditOpenRun(ctx context.Context, c domain.Caller) {
	slog.InfoContext(ctx, "app.run.openapi", "audit", true, "event", "app.run.openapi", "app_id", c.App, "tenant_id", c.Tenant,
		"caller_kind", c.StoredRole(), "mode", c.Mode, "surface", "apps")
}

func (a API) rejectOpenRun(w http.ResponseWriter, r *http.Request, req domain.Request, err error) {
	var bad *identity.Rejection
	var readiness *workflow.TestNotReady
	switch {
	case errors.As(err, &readiness):
		var details []fields
		for _, item := range readiness.Credentials {
			if item.Status != "connected" {
				details = append(details, fields{"type": item.Status, "loc": []string{"credentials", item.Node}, "msg": "Test credential is " + item.Status + "."})
			}
		}
		httpserver.WriteJSON(w, 400, fields{"code": "test_credentials_not_ready", "status": 400, "message": "Every EndUser tool node needs a ready test credential before a draft test can run.", "hint": "Choose a test credential for each listed node in the Dify console draft, then retest.", "details": details})
	case errors.Is(err, run.ErrNoWorkflow) && req.Origin == "debugger":
		httpserver.WriteError(w, 400, "bad_request", "invalid run input")
	case errors.Is(err, run.ErrNoWorkflow) && req.Workflow != "":
		draft, lookupErr := a.Service.Workflows.Runs.IsDraft(r.Context(), req.Principal, req.Workflow)
		switch {
		case lookupErr != nil:
			reject(w, lookupErr)
		case draft:
			httpserver.WriteError(w, 400, "bad_request", fmt.Sprintf("Cannot use draft workflow version. Workflow ID: %s. Please use a published workflow version or leave workflow_id empty.", req.Workflow))
		default:
			httpserver.WriteError(w, 404, "not_found", "Workflow not found with id: "+req.Workflow)
		}
	case errors.Is(err, run.ErrNoWorkflow) && req.Origin != "debugger":
		httpserver.WriteJSON(w, 409, fields{"code": "app_not_published", "message": "This app has never been published, so it has no version to run.", "status": 409, "hint": "Publish the draft with publish.console_app, or test the draft with the test.console_app op for its mode."})
	case errors.As(err, &bad) && bad.Code == "invalid_param":
		httpserver.WriteError(w, 400, "bad_request", "invalid run input")
	default:
		reject(w, err)
	}
}

func (a API) openWorkflow(draft bool) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	op := "run.console_app.workflow"
	if draft {
		op = "test.console_app.workflow"
	}
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		flows := a.Service.Workflows
		req, job, ok := a.openStart(w, r, c, "workflow", draft, op)
		if !ok {
			return
		}
		e, err := flows.Submit(r.Context(), workflow.Request{Run: req.JobRun, Target: run.Target{Principal: req.Principal, Workflow: req.Workflow, Draft: draft}, Origin: req.Origin, Session: req.Session, Inputs: req.Inputs, Files: req.Files})
		if err != nil {
			job.discard(r)
			a.rejectOpenRun(w, r, req, err)
			return
		}
		auditOpenRun(r.Context(), req.Caller)
		if a.launchOpen(w, r, job, req.App, e.Owner.Run, e.Task, "", "") {
			return
		}
		sub := execution.Subscription{Reader: flows, Principal: req.Principal, ID: e.Owner.Run, Origin: req.Origin}
		streamOpenRun(w, r, sub, 0, nil)
	}
}

func streamOpenRun(w http.ResponseWriter, r *http.Request, sub execution.Subscription, cursor int64, initial []run.StreamEvent) {
	writer, err := sse.NewWriter(w)
	if err != nil {
		reject(w, err)
		return
	}
	err = sub.Follow(r.Context(), cursor, initial, func(ev run.StreamEvent) error {
		if ev.Kind == "ping" {
			return writer.WritePing()
		}
		if ev.Kind == "human_input_required" && sub.Origin != "debugger" {
			return writer.WriteData(withOpenFormHints(ev.Body, sub.Principal.App))
		}
		return writer.WriteData(ev.Body)
	})
	if err != nil && r.Context().Err() == nil {
		_ = writer.WriteData(fields{"event": "error", "status": 500, "code": "internal_server_error", "message": "Workflow stream interrupted."})
	}
}

func openFormHints(data fields, app string) []fields {
	token, _ := data["form_token"].(string)
	if token == "" {
		return nil
	}
	inputs, _ := data["inputs"].([]any)
	actions, _ := data["actions"].([]any)
	blank := fields{}
	for _, raw := range inputs {
		f, _ := raw.(fields)
		key, _ := f["output_variable_name"].(string)
		if key == "" {
			return nil
		}
		blank[key] = nil
	}
	var hints []fields
	for _, raw := range actions {
		action, _ := raw.(fields)
		id, _ := action["id"].(string)
		if id == "" {
			return nil
		}
		title, _ := action["title"].(string)
		if title == "" {
			title = id
		}
		hints = append(hints, fields{"summary": title, "op": "submit.run.form", "input": fields{"app_id": app, "form_token": token, "action": id, "inputs": blank}, "form": inputs})
	}
	return hints
}

func withOpenFormHints(raw json.RawMessage, app string) any {
	var event fields
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&event) != nil {
		return raw
	}
	data, _ := event["data"].(fields)
	hints := openFormHints(data, app)
	if len(hints) == 0 {
		return raw
	}
	event["hints"] = hints
	return event
}

func missingRun(w http.ResponseWriter) {
	httpserver.WriteError(w, 404, "run_not_found", "No run with this id exists for this app.")
}

func (a API) openStopRun(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	if c.App.Mode != "workflow" && c.App.Mode != "advanced-chat" {
		httpserver.OpenModeMismatch(w)
		return
	}
	wake, err := a.Service.Workflows.Runs.SignalRunStop(r.Context(), openActor(c).Principal, r.PathValue("run_id"))
	switch {
	case errors.Is(err, run.ErrNoRun):
		missingRun(w)
	case errors.Is(err, run.ErrNotStoppable):
		httpserver.WriteError(w, 409, "run_not_stoppable", "This run has already finished, or it started before runs recorded a stop id; stop it from the console.")
	case err != nil:
		reject(w, err)
	default:
		a.Launcher.Start(wake)
		httpserver.WriteJSON(w, 200, fields{"result": "success"})
	}
}

func (a API) openEvents(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	q := httpserver.OpenQuery(r)
	snapshot := q.BoolDefault("include_state_snapshot", false)
	follow := q.BoolDefault("continue_on_pause", false)
	if !q.ValidFields(w) {
		return
	}
	if c.App.Mode != "workflow" && c.App.Mode != "advanced-chat" {
		httpserver.WriteError(w, 422, "unprocessable_entity", "mode_not_supported_for_event_reconnect")
		return
	}
	id, err := uuid.Parse(r.PathValue("run_id"))
	if err != nil {
		missingRun(w)
		return
	}
	sub := execution.Subscription{Reader: a.Service.Workflows, ID: id.String(), Principal: openActor(c).Principal, Origin: "openapi", ContinueOnPause: follow}
	job, fresh := a.startJob(w, r, openActor(c), "get.run.event", sub.ID)
	if !fresh {
		if job != nil {
			a.answerJob(w, r, job.OpenJob, c.App.AppID, job.deadline, false)
		}
		return
	}
	state, initial, err := sub.Snapshot(r.Context(), snapshot && job == nil)
	if err != nil {
		job.discard(r)
		reject(w, err)
		return
	}
	if job != nil {
		a.answerJob(w, r, job.OpenJob, c.App.AppID, job.deadline, false)
		return
	}
	sub.Chat = state.Chat
	streamOpenRun(w, r, sub, state.Cursor, initial)
}

// Check the app mode before parsing the body or accepting an upload.
func (a API) openGraph(mode, kind string, next func(http.ResponseWriter, *http.Request, identity.OpenCaller)) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		if c.App.Mode != "workflow" && c.App.Mode != "advanced-chat" || mode != "" && c.App.Mode != mode {
			httpserver.OpenModeMismatch(w)
			return
		}
		if _, err := a.Apps.OpenSettingScope(r.Context(), c, kind, kind == "test"); err != nil {
			reject(w, err)
			return
		}
		next(w, r, c)
	}
}
