package transport

import (
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) innerExportDSL(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	opts := usecase.AppExportOptions{YAML: true, IncludeSecret: strings.EqualFold(q.Get("include_secret"), "true")}
	if q.Has("workflow_id") {
		version, err := uuid.Parse(q.Get("workflow_id"))
		if err != nil {
			httpserver.WriteError(w, 400, "invalid_workflow_id", "workflow_id must be a valid UUID")
			return
		}
		opts.WorkflowID = version.String()
	}
	app, err := uuid.Parse(r.PathValue("app"))
	if err != nil {
		httpserver.WriteJSON(w, 404, domain.View{"message": "app not found"})
		return
	}
	sc, err := a.Service.Apps.EnterpriseExportScope(r.Context(), app.String(), opts.WorkflowID)
	var export usecase.AppExport
	if err == nil {
		export, err = a.Service.ExportApp(r.Context(), sc, opts)
	}
	switch {
	case err == nil:
		httpserver.WriteJSON(w, 200, domain.View{"data": export.YAML})
	case errors.Is(err, domain.ErrMissing), errors.Is(err, domain.ErrAgentMissing):
		httpserver.WriteJSON(w, 404, domain.View{"message": "app not found"})
	case errors.Is(err, domain.ErrRestoreDraft):
		httpserver.WriteError(w, 400, "workflow_version_not_published", "Cannot use draft workflow version. Workflow ID: "+opts.WorkflowID+". Please use a published workflow version or leave workflow_id empty.")
	case opts.WorkflowID != "" && errors.Is(err, domain.ErrNoVersion):
		httpserver.WriteError(w, 404, "workflow_version_not_found", "Workflow version not found. Workflow ID: "+opts.WorkflowID+".")
	default:
		httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
	}
}
