package transport

import (
	"context"
	"net/http"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/sse"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) inspectorRoutes(mux *http.ServeMux) {
	for _, version := range []string{"draft", "published"} {
		prefix := "/workflows/" + version + "/runs/{run_id}/node-outputs"
		a.console(mux, "GET", prefix+"/events", "app_view_layout", a.outputStream)
		for _, suffix := range []string{"", "/{node}", "/{node}/{output}/preview"} {
			a.console(mux, "GET", prefix+suffix, "app_view_layout", a.inspectRun)
		}
	}
}

func (a API) inspectRun(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	node := r.PathValue("node")
	report, preview, err := a.Service.InspectRun(r.Context(), p, r.PathValue("run_id"), node, r.PathValue("output"))
	if err != nil {
		reject(w, err)
		return
	}
	switch {
	case preview != nil:
		httpserver.WriteJSON(w, 200, preview)
	case node != "":
		httpserver.WriteJSON(w, 200, report.Nodes[0])
	default:
		httpserver.WriteJSON(w, 200, report)
	}
}

func (a API) outputStream(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	defer cancel()
	report, _, err := a.Service.InspectRun(ctx, p, r.PathValue("run_id"), "", "")
	if err != nil {
		reject(w, err)
		return
	}
	writer, err := sse.NewWriter(w)
	if err != nil || writer.WriteEvent("snapshot", 0, report) != nil {
		return
	}
	cursor, status := report.Cursor, report.Status
	var eventID int64
	last := time.Now()
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		if (domain.Run{Status: status}).Terminal() {
			_ = writer.WriteEvent("workflow_run_completed", eventID+1, map[string]string{"workflow_run_id": report.Run, "workflow_run_status": status})
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		changes, err := a.Service.Runs.OutputChanges(ctx, p, report.Run, cursor)
		if err != nil {
			return
		}
		cursor = changes.Cursor
		// Drain all pages before emitting completion, even for a run that
		// finished while the first snapshot was being sent.
		if !changes.More {
			status = changes.Status
		}
		refreshed := make(map[string]usecase.NodeOutputs)
		for _, node := range changes.Nodes {
			detail, ok := refreshed[node]
			if !ok {
				update, _, err := a.Service.InspectRun(ctx, p, report.Run, node, "")
				if err != nil {
					if usecase.Failure(err).Status == 404 {
						continue
					}
					eventID++
					if writer.WriteEvent("error", eventID, map[string]string{"node_id": node, "message": "failed to refresh node detail"}) != nil {
						return
					}
					continue
				}
				detail = update.Nodes[0]
				refreshed[node] = detail
			}
			eventID++
			if writer.WriteEvent("node_changed", eventID, detail) != nil {
				return
			}
			last = time.Now()
		}
		if time.Since(last) >= 15*time.Second {
			if writer.KeepAlive() != nil {
				return
			}
			last = time.Now()
		}
	}
}
