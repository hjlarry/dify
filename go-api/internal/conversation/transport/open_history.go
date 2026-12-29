package transport

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) openRuns(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
	b := httpserver.OpenQuery(r)
	f := run.RunFilter{Principal: openActor(c).Principal, Origin: "debugging"}
	if cursor := b.String("last_id", false, 0); cursor != nil {
		if id, err := uuid.Parse(*cursor); err != nil {
			b.Reject("last_id", "value_error", "Value error, must be a valid UUID")
		} else {
			f.Last = id.String()
		}
	}
	f.Limit = b.QueryInt("limit", 20, 1, 100)
	if status := b.String("status", false, 0); status != nil {
		switch *status {
		case "running", "succeeded", "failed", "stopped", "partial-succeeded":
			f.Status = *status
		default:
			b.Reject("status", "literal_error", "Input should be <WorkflowExecutionStatus.RUNNING: 'running'>, <WorkflowExecutionStatus.SUCCEEDED: 'succeeded'>, <WorkflowExecutionStatus.FAILED: 'failed'>, <WorkflowExecutionStatus.STOPPED: 'stopped'> or <WorkflowExecutionStatus.PARTIAL_SUCCEEDED: 'partial-succeeded'>")
		}
	}
	if origin := b.String("triggered_from", false, 0); origin != nil {
		f.Origin = *origin
		if f.Origin != "debugging" && f.Origin != "app-run" {
			b.Reject("triggered_from", "literal_error", "Input should be <WorkflowRunTriggeredFrom.DEBUGGING: 'debugging'> or <WorkflowRunTriggeredFrom.APP_RUN: 'app-run'>")
		}
	}
	if !b.ValidFields(w) {
		return
	}
	data, more, err := a.Service.Workflows.Runs.RunPage(r.Context(), f)
	if errors.Is(err, run.ErrRunCursor) {
		httpserver.WriteError(w, 400, "bad_request", "Last workflow run not exists")
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	hints := []fields{}
	if more && len(data) > 0 {
		var last struct {
			ID string `json:"id"`
		}
		if err = json.Unmarshal(data[len(data)-1], &last); err != nil {
			reject(w, err)
			return
		}
		input := fields{"app_id": f.App, "last_id": last.ID, "limit": f.Limit, "triggered_from": f.Origin}
		if f.Status != "" {
			input["status"] = f.Status
		}
		hints = append(hints, fields{"op": "get.run", "summary": "Next page", "input": input})
	}
	httpserver.WriteJSON(w, 200, fields{"limit": f.Limit, "data": data, "has_more": more, "hints": hints})
}

func (a API) openRunDetail(nodes bool) func(http.ResponseWriter, *http.Request, identity.OpenCaller) {
	return func(w http.ResponseWriter, r *http.Request, c identity.OpenCaller) {
		id, err := uuid.Parse(r.PathValue("run_id"))
		if err != nil {
			missingRun(w)
			return
		}
		p := openActor(c).Principal
		runs := a.Service.Workflows.Runs
		row, err := runs.RunDetail(r.Context(), p, id.String())
		if errors.Is(err, run.ErrNoRun) {
			missingRun(w)
			return
		}
		if err != nil {
			reject(w, err)
			return
		}
		if !nodes {
			httpserver.WriteJSON(w, 200, row)
			return
		}
		steps, err := runs.NodeTraces(r.Context(), p, id.String(), "")
		if err != nil {
			reject(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, fields{"data": execution.NodeDetails(steps, false)})
	}
}
