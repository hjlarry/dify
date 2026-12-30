package transport

import (
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) exportResults(mux *http.ServeMux) {
	a.exportRoutes(mux)
	const root = "/workspaces/current/log-exports/results"
	a.handle(mux, "GET", root, "", false, a.readExports)
	a.handle(mux, "DELETE", root+"/{kind}/{target}/{task}", "", false, a.dismissExport)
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

func (a API) dismissExport(w http.ResponseWriter, r *http.Request, sc domain.Scope) error {
	if err := exportScope(r, sc); err != nil {
		return err
	}
	target, err := uuid.Parse(r.PathValue("target"))
	task, err2 := uuid.Parse(r.PathValue("task"))
	if err != nil || err2 != nil {
		return domain.ErrMissing
	}
	if err := a.Service.DismissExport(r.Context(), sc, r.PathValue("kind"), target.String(), task.String()); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
