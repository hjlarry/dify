package transport

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (a API) previewCallStatuses(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	q := r.URL.Query()
	var err error
	invalid := func() { httpserver.WriteError(w, 400, "invalid_param", "Invalid preview status query.") }
	for key := range q {
		if key != "limit" && key != "after_call_id" {
			invalid()
			return
		}
	}
	limit := 100
	if q.Has("limit") {
		limit, err = strconv.Atoi(strings.TrimSpace(q.Get("limit")))
		if err != nil || limit < 1 || limit > 100 {
			invalid()
			return
		}
	}
	var after string
	if q.Has("after_call_id") {
		id, err := uuid.Parse(q.Get("after_call_id"))
		if err != nil {
			invalid()
			return
		}
		after = id.String()
	}
	run, err := uuid.Parse(r.PathValue("run_id"))
	if err != nil {
		reject(w, domain.ErrNoRun)
		return
	}
	page, err := a.Service.Runs.PreviewCallStatuses(r.Context(), p, mode, run.String(), after, limit)
	if err != nil {
		reject(w, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	httpserver.WriteJSON(w, 200, page)
}

func (a API) workflowCallNodes(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	nodes, err := a.Service.Runs.WorkflowCallNodes(r.Context(), p, mode, r.PathValue("run_id"))
	if err != nil {
		reject(w, err)
		return
	}
	httpserver.WriteJSON(w, 200, map[string]any{"data": nodes})
}
