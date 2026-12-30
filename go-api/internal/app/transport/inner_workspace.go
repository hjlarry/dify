package transport

import (
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterEnterprise(mux *http.ServeMux, guard func(http.HandlerFunc) http.HandlerFunc, datasets usecase.WorkspaceDatasets) {
	mux.HandleFunc("GET /inner/api/enterprise/apps", guard(a.innerApps))
	mux.HandleFunc("GET /inner/api/enterprise/apps/{app}", guard(a.innerApp))
	mux.HandleFunc("GET /inner/api/enterprise/apps/{app}/dsl", guard(a.innerExportDSL))
	mux.HandleFunc("POST /inner/api/enterprise/workspaces/{workspace}/dsl/import", guard(a.innerImportDSL))
	mux.HandleFunc("DELETE /inner/api/enterprise/workspace/{workspace}/resources", guard(func(w http.ResponseWriter, r *http.Request) {
		raw := r.PathValue("workspace")
		id, err := uuid.Parse(raw)
		if err != nil || len(raw) != 36 {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
			return
		}
		if err := a.Service.CleanupWorkspace(r.Context(), id.String(), datasets); err != nil {
			slog.ErrorContext(r.Context(), "workspace cleanup failed", "workspace", id.String(), "error", err)
			httpserver.WriteError(w, 500, "internal_server_error", "Internal Server Error")
			return
		}
		httpserver.WriteJSON(w, 202, map[string]string{"message": "workspace resource cleanup accepted."})
	}))
}
