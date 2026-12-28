package transport

import (
	"errors"
	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"net/http"
)

type consoleAction func(http.ResponseWriter, *http.Request, domain.Principal, string)

func (a API) consoleRoutes(mux *http.ServeMux) {
	if a.Required == nil || a.Apps == nil {
		return
	}
	a.console(mux, "GET", "/workflow-app-logs", "app_log_and_annotation", a.consoleLogs)
}
func (a API) console(mux *http.ServeMux, method, path, permission string, action consoleAction) {
	mux.HandleFunc(method+" /console/api/apps/{app}"+path, a.Required(func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("app")
		if uuid.Validate(id) != nil {
			httpserver.WriteError(w, 404, "not_found", "App not found")
			return
		}
		scope, err := a.Apps.Authorize(r.Context(), id, permission, false)
		if err != nil {
			reject(w, err)
			return
		}
		mode, err := a.Service.Runs.AppMode(r.Context(), scope.Tenant, scope.App)
		if errors.Is(err, domain.ErrNoWorkflow) {
			httpserver.WriteError(w, 404, "not_found", "App not found")
			return
		}
		if err != nil {
			reject(w, err)
			return
		}
		action(w, r, domain.Principal{Tenant: scope.Tenant, App: scope.App, Role: "account", User: scope.Account}, mode)
	}))
}
