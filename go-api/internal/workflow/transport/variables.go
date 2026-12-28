package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func (a API) variableRoutes(mux *http.ServeMux) {
	const prefix = "/workflows/draft/"
	const permission = "app_view_layout"
	a.console(mux, "GET", prefix+"variables", permission, a.listVariables)
	a.console(mux, "GET", prefix+"system-variables", permission, a.nodeVariables)
	a.console(mux, "GET", prefix+"nodes/{node}/variables", permission, a.nodeVariables)
	a.console(mux, "GET", prefix+"variables/{variable}", permission, a.variable)
}

func (a API) listVariables(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	page, ok := pageNumber(r.URL.Query(), "page", 1, 100000)
	limit, valid := pageNumber(r.URL.Query(), "limit", 20, 100)
	if !ok || !valid {
		httpserver.WriteError(w, 400, "invalid_param", "Invalid pagination")
		return
	}
	if _, err := a.Service.Runs.Definition(r.Context(), domain.Target{Principal: p, Draft: true}); err != nil {
		rejectDraft(w, err)
		return
	}
	rows, n, err := a.Service.Runs.DraftPage(r.Context(), p, page, limit)
	if err != nil {
		reject(w, err)
		return
	}
	items := make([]engine.Fields, len(rows))
	for i, v := range rows {
		items[i] = usecase.DraftSummary(v)
	}
	var total any
	if page == 1 {
		total = n
	}
	httpserver.WriteJSON(w, 200, engine.Fields{"items": items, "total": total})
}

func (a API) nodeVariables(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	node := r.PathValue("node")
	if node == "sys" || node == "conversation" {
		httpserver.WriteError(w, 400, "invalid_param", "Reserved node ID")
		return
	}
	if node == "" {
		node = "sys"
	}
	rows, err := a.Service.Runs.DraftValues(r.Context(), p, []string{node})
	if err != nil {
		reject(w, err)
		return
	}
	items := make([]engine.Fields, len(rows))
	for i, v := range rows {
		items[i], err = a.Service.Inspect(r.Context(), p, v)
		if err != nil {
			reject(w, err)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, engine.Fields{"items": items})
}

func variableError(w http.ResponseWriter, err error) {
	if errors.Is(err, domain.ErrNoDraftValue) {
		httpserver.WriteError(w, 404, "not_found", "Draft variable not found")
		return
	}
	rejectDraft(w, err)
}

func (a API) variable(w http.ResponseWriter, r *http.Request, p domain.Principal, mode string) {
	if !workflowMode(w, mode, true) {
		return
	}
	row, err := a.Service.Runs.DraftValue(r.Context(), p, r.PathValue("variable"))
	if err != nil {
		variableError(w, err)
		return
	}
	obj, err := a.Service.Inspect(r.Context(), p, row)
	if err != nil {
		variableError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpserver.WriteJSON(w, 200, obj)
}
