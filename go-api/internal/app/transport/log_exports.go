package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) exportResults(mux *http.ServeMux) {
	a.exportRoutes(mux)
	const root = "/workspaces/current/log-exports/results"
	a.handle(mux, "GET", root, "", false, a.readExports)
	for _, method := range []string{"DELETE", "POST"} {
		a.handle(mux, method, root+"/{kind}/{target}/{task}", "", false, a.exportResult)
	}
}

func exportScope(r *http.Request, sc domain.Scope) error {
	q := r.URL.Query()
	workspace, e := uuid.Parse(q.Get("workspace_id"))
	account, e2 := uuid.Parse(q.Get("account_id"))
	if e != nil || e2 != nil {
		return domain.ErrExportScope
	}
	if workspace.String() != sc.Tenant || account.String() != sc.Account {
		return domain.ErrExportForbidden
	}
	return nil
}

func (a API) readExports(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if err := exportScope(r, sc); err != nil {
		return err
	}
	q := r.URL.Query()
	var offset int64
	if q.Has("offset") {
		var err error
		offset, err = strconv.ParseInt(q.Get("offset"), 10, 32)
		if err != nil || offset < 0 {
			return domain.ErrExportScope
		}
	}
	page, err := a.Service.ListExportResults(r.Context(), sc, int(offset))
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, http.StatusOK, page)
	return nil
}

func (a API) exportResult(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if err := exportScope(r, sc); err != nil {
		return err
	}
	target, err := uuid.Parse(r.PathValue("target"))
	task, err2 := uuid.Parse(r.PathValue("task"))
	if err != nil || err2 != nil {
		return domain.ErrMissing
	}
	kind := r.PathValue("kind")
	if r.Method == http.MethodPost {
		t, err := a.Service.RetryExport(r.Context(), sc, kind, target.String(), task.String())
		if errors.Is(err, domain.ErrExportMissing) {
			return identity.Reject(404, "log_export_result_not_found", "The failed log export is no longer available.")
		}
		if err != nil {
			return exportError(kind, err)
		}
		writeExport(w, http.StatusAccepted, exportState(t))
		return nil
	}
	if err := a.Service.DismissExport(r.Context(), sc, kind, target.String(), task.String()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func exportState(t domain.ExportTask) domain.View {
	return domain.View{"status": t.Status, "task_id": t.ID, "estimated_rows": t.Estimated, "progress": t.Progress}
}

func writeExport(w http.ResponseWriter, code int, view domain.View) {
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, code, view)
}

func (a API) latestExport(w http.ResponseWriter, r *http.Request, sc domain.Scope, kind, target, _ string) error {
	t, err := a.Service.LatestExport(r.Context(), sc, kind, target)
	if err != nil {
		return err
	}
	var task domain.View
	if t != nil {
		task = exportState(*t)
		task["expires_at"] = t.Expires
		task["filters"] = t.Filters.Values(kind, true)
		task["identity_labels"] = append([]domain.ExportLabel{}, t.Labels...)
	}
	writeExport(w, http.StatusOK, domain.View{"task": task})
	return nil
}

func (a API) cancelExport(w http.ResponseWriter, r *http.Request, sc domain.Scope, kind, target, id string) error {
	t, err := a.Service.CancelExport(r.Context(), sc, kind, target, id)
	if err != nil {
		return err
	}
	writeExport(w, http.StatusOK, exportState(t))
	return nil
}

func (a API) exportStatus(w http.ResponseWriter, r *http.Request, sc domain.Scope, kind, target, id string) error {
	ctx := r.Context()
	t, err := a.Service.ExportStatus(ctx, sc, kind, target, id)
	if err != nil {
		return err
	}
	if r.Method == http.MethodPut {
		var body struct {
			Enabled *bool `json:"enabled"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, bodyLimit))
		if err := dec.Decode(&body); err != nil || body.Enabled == nil || dec.Decode(new(any)) != io.EOF {
			return identity.Reject(422, "unprocessable_entity", "A boolean enabled field is required.")
		}
		state, err := a.Service.SetExportMail(ctx, sc, t, *body.Enabled)
		if err != nil {
			return err
		}
		writeExport(w, http.StatusOK, domain.View{"email_notification": state})
		return nil
	}
	data := exportState(t)
	state, err := a.Service.ExportMailState(ctx, sc, t)
	if err != nil {
		return err
	}
	if state != "" {
		data["email_notification"] = state
	}
	writeExport(w, http.StatusOK, data)
	return nil
}
