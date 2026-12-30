package transport

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	models "github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func pluginInt(body fields, key string, fallback int) (int, bool) {
	v, ok := body[key]
	if !ok {
		return fallback, true
	}
	switch n := v.(type) {
	case json.Number:
		f, err := n.Float64()
		return int(f), err == nil && f == float64(int(f))
	case string:
		i, err := strconv.Atoi(n)
		return i, err == nil
	case bool:
		if n {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

func (a API) pluginModels(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, body fields) {
	q := models.ModelQuery{}
	q.Type, _ = body["model_type"].(string)
	providerName, hasProvider := body["provider"].(string)
	q.Provider = providerName
	name, hasModel := body["model"].(string)
	if hasModel {
		q.Model = &name
	}
	var offsetOK, limitOK bool
	q.Offset, offsetOK = pluginInt(body, "offset", 0)
	q.Limit, limitOK = pluginInt(body, "limit", 50)
	if !offsetOK || !limitOK || !hasProvider && body["provider"] != nil || !hasModel && body["model"] != nil || !q.Valid() {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	page, err := a.Service.Workflows.Providers.PluginModels(r.Context(), provider.Scope{Tenant: actor.Tenant, Account: actor.User}, q)
	if err != nil {
		httpserver.WriteJSON(w, 200, fields{"data": nil, "error": "Could not resolve installed models."})
		return
	}
	httpserver.WriteJSON(w, 200, fields{"data": page, "error": ""})
}
