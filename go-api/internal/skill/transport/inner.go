package transport

import (
	"errors"
	"net/http"

	"github.com/google/uuid"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/skill/domain"
)

func (a API) RegisterInner(mux *http.ServeMux, key string) {
	mux.HandleFunc("GET /inner/api/skills/{skill_id}/pull", httpserver.PluginInner(key, a.pull))
}

func (a API) pull(w http.ResponseWriter, r *http.Request) {
	ready, err := a.Auth.Installed(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if !ready {
		writeError(w, identity.ErrNotSetup)
		return
	}
	tenant := r.URL.Query().Get("tenant_id")
	if uuid.Validate(tenant) != nil {
		httpserver.WriteJSON(w, 400, map[string]string{"code": "invalid_request", "message": "tenant_id is required"})
		return
	}
	name, data, err := a.Store.ExportVersion(r.Context(), domain.Scope{Tenant: tenant}, r.PathValue("skill_id"), "")
	if err != nil {
		var failure *domain.Failure
		if errors.As(err, &failure) {
			httpserver.WriteJSON(w, failure.Status, map[string]string{"code": failure.Code, "message": failure.Message})
		} else {
			writeError(w, err)
		}
		return
	}
	sendFile(w, r, name, "application/zip", true, data)
}
