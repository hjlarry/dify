package transport

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) runRoutes(mux *http.ServeMux) {
	a.inspectorRoutes(mux)
	a.callLogRoutes(mux)
	a.console(mux, "GET", "/workflow-runs/{run_id}/agent-call-statuses", "app_test_and_run", a.previewCallStatuses)
	a.console(mux, "GET", "/workflow-app-logs/{run_id}/agent-call-node-executions", "app_log_and_annotation", a.workflowCallNodes)
	const permission = "app_create_and_management"
	for _, path := range []string{"/workflow-runs", "/advanced-chat/workflow-runs"} {
		a.console(mux, "GET", path, permission, a.history)
		a.console(mux, "GET", path+"/count", permission, a.history)
	}
	a.console(mux, "GET", "/workflow-runs/{run_id}", permission, a.runDetail)
	a.console(mux, "GET", "/workflow-runs/{run_id}/node-executions", permission, a.executionList)
	a.console(mux, "GET", "/workflow-runs/{run_id}/node-executions/{execution}/children", permission, a.executionList)
}

func rangeStart(s string) (time.Time, bool) {
	if len(s) < 2 {
		return time.Time{}, false
	}
	s = strings.ToLower(s)
	unit := map[byte]time.Duration{'s': time.Second, 'm': time.Minute, 'h': time.Hour, 'd': 24 * time.Hour}[s[len(s)-1]]
	count, err := strconv.ParseUint(s[:len(s)-1], 10, 63)
	if err != nil || unit == 0 || count > uint64((1<<63-1)/unit) {
		return time.Time{}, false
	}
	return time.Now().UTC().Add(-time.Duration(count) * unit), true
}

func (a API) history(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	chat := strings.Contains(r.URL.Path, "/advanced-chat/")
	if !workflowMode(w, mode, true) {
		return
	}
	if chat && mode != "advanced-chat" {
		httpserver.WriteError(w, 404, "not_found", "App not found")
		return
	}
	q := r.URL.Query()
	f := domain.RunFilter{Principal: p, Origin: q.Get("triggered_from"), Status: q.Get("status"), Chat: chat}
	invalid := func() { httpserver.WriteError(w, 400, "invalid_param", "Invalid workflow run filter") }
	if !q.Has("triggered_from") {
		f.Origin = "debugging"
	}
	if f.Origin != "app-run" && f.Origin != "debugging" {
		invalid()
		return
	}
	if q.Has("status") {
		switch f.Status {
		case "running", "succeeded", "failed", "stopped", "partial-succeeded":
		default:
			invalid()
			return
		}
	}
	var ok bool
	if strings.HasSuffix(r.URL.Path, "/count") {
		if q.Has("time_range") {
			f.After, ok = rangeStart(q.Get("time_range"))
			if !ok {
				invalid()
				return
			}
		}
		counts, err := a.Service.Runs.RunCounts(r.Context(), f)
		if err != nil {
			reject(w, err)
			return
		}
		httpserver.WriteJSON(w, 200, counts)
		return
	}
	f.Limit, ok = pageNumber(q, "limit", 20, 100)
	f.Last = q.Get("last_id")
	if !ok || q.Has("last_id") && f.Last == "" {
		invalid()
		return
	}
	data, more, err := a.Service.Runs.RunPage(r.Context(), f)
	if errors.Is(err, domain.ErrRunCursor) {
		httpserver.WriteError(w, 400, "invalid_param", "Last workflow run not exists")
		return
	}
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, engine.Fields{"data": data, "has_more": more, "limit": f.Limit})
}
func (a API) runDetail(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	row, err := a.Service.Runs.RunDetail(r.Context(), p, r.PathValue("run_id"))
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, row)
}

func (a API) executionList(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	parent := r.PathValue("execution")
	traces, err := a.Service.Runs.NodeTraces(r.Context(), p, r.PathValue("run_id"), parent)
	if err != nil {
		reject(w, err)
		return
	}
	checked := map[string]bool{p.App: true}
	for _, row := range traces {
		if checked[row.App] {
			continue
		}
		if _, err := a.Apps.Authorize(r.Context(), row.App, "app_create_and_management", false); err != nil {
			if usecase.Failure(err).Status == http.StatusForbidden {
				httpserver.WriteError(w, 403, "forbidden", "You do not have permission to view this tool's internal execution details.")
				return
			}
			reject(w, err)
			return
		}
		checked[row.App] = true
	}
	httpserver.WriteJSON(w, 200, engine.Fields{"data": usecase.NodeDetails(traces, parent != "")})
}
