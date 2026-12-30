package transport

import (
	"net/http"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func (a API) RegisterDefaultCredential(mux *http.ServeMux, key string) {
	mux.HandleFunc("POST /inner/api/datasource-credentials/default", httpserver.PluginInner(key, a.defaultCredential))
}

func (a API) defaultCredential(w http.ResponseWriter, r *http.Request) {
	var payload map[string]string
	if !httpserver.DecodeJSON(w, r, &payload, 32<<10) {
		return
	}
	tenant, plugin, name := payload["tenant_id"], payload["plugin_id"], payload["provider"]
	if len(payload) != 3 || uuid.Validate(tenant) != nil || plugin == "" || utf8.RuneCountInString(plugin) > 512 || name == "" || utf8.RuneCountInString(name) > 256 {
		httpserver.WriteError(w, 400, "invalid_param", "Invalid datasource credential request.")
		return
	}
	result, err := a.Service.DefaultSourceCredential(r.Context(), tenant, domain.SourceProvider{Plugin: plugin, Name: name})
	if err != nil {
		httpserver.WriteError(w, 500, "internal_server_error", "Unable to resolve datasource credential.")
		return
	}
	httpserver.WriteJSON(w, 200, domain.Object{"credential": result})
}
