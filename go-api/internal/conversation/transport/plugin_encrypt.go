package transport

import (
	"errors"
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func (a API) pluginEncrypt(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
	op, _ := b["opt"].(string)
	id, _ := b["identity"].(string)
	data, _ := b["data"].(fields)
	if _, set := b["data"]; !set {
		data = fields{}
	}
	var config []fields
	entries, ok := b["config"].([]any)
	if !ok && b["config"] != nil || b["namespace"] != "endpoint" {
		httpserver.WriteError(w, 400, "invalid_param", "invalid endpoint config")
		return
	}
	for _, raw := range entries {
		entry, _ := raw.(fields)
		config = append(config, entry)
	}
	result, err := a.Service.Workflows.Providers.EndpointConfig(r.Context(), actor.Tenant, id, op, data, config)
	if errors.Is(err, provider.ErrInvalid) {
		httpserver.WriteError(w, 400, "invalid_param", "invalid endpoint config")
		return
	}
	if err != nil {
		httpserver.WriteJSON(w, 200, fields{"error": "Endpoint configuration failed.", "data": nil})
		return
	}
	httpserver.WriteJSON(w, 200, fields{"error": "", "data": fields{"data": result}})
}
