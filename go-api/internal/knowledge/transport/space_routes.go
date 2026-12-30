package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

const spaceRoot = "/console/api/knowledge-fs"

func (a API) RegisterSpaces(mux *http.ServeMux, agentShell bool) {
	// The product may be off even when a base URL and keys are configured.
	// Availability follows the validated gateway and the deployment edition.
	enabled := a.Service.Spaces != nil
	mux.HandleFunc("GET "+spaceRoot+"/features", a.Required(func(w http.ResponseWriter, r *http.Request) {
		httpserver.WriteJSON(w, 200, object{"upload_enabled": enabled, "agent_enabled": enabled && agentShell})
	}))
	if !enabled {
		mux.HandleFunc("GET "+spaceRoot+"/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
			httpserver.WriteError(w, 404, "not_found", "The requested URL was not found on the server. If you entered the URL manually please check your spelling and try again.")
		})
	}
}
