package transport

import (
	"context"
	"encoding/json"
	"errors"

	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/commercial"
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

func (a API) pluginModel(ctx context.Context, actor domain.FileOwner, b fields, kind string) (provider.Model, error) {
	id, _ := b["provider"].(string)
	model, _ := b["model"].(string)
	entry, err := provider.ModelID(id)
	if err != nil || model == "" {
		return provider.Model{}, provider.ErrInvalid
	}
	if typ, ok := b["model_type"]; ok && typ != kind {
		return provider.Model{}, provider.ErrInvalid
	}
	return a.Service.Workflows.Providers.PluginModel(ctx, provider.Scope{Tenant: actor.Tenant, Account: actor.User}, provider.Target{Provider: entry, Model: model, Type: kind}, b["app_type"], b["created_by"])
}

func pluginResult(w http.ResponseWriter, data any, err error, retryInfo bool) {
	if err == nil {
		httpserver.WriteJSON(w, 200, fields{"data": data, "error": ""})
		return
	}
	if errors.Is(err, provider.ErrInvalid) {
		httpserver.WriteError(w, 400, "invalid_param", "invalid payload")
		return
	}
	response := fields{"data": nil, "error": "Model invocation failed."}
	if retryInfo {
		code, status := "invocation_failed", 0
		var p *provider.PluginError
		var kind string
		if errors.As(err, &p) {
			kind = p.Kind
		}
		switch {
		case kind == "InvokeRateLimitError" || p != nil && p.Status == 429 || errors.Is(err, commercial.ErrQuotaExceeded):
			code, status = "rate_limited", 429
		case errors.Is(err, context.DeadlineExceeded) || p != nil && p.Status == 504:
			code, status = "timeout", 504
		case kind == "InvokeConnectionError" || kind == "InvokeServerUnavailableError" || errors.Is(err, provider.ErrDaemon) || p != nil && p.Status == 503:
			code, status = "unavailable", 503
		}
		response["error_code"], response["retryable"] = code, status != 0
		if status != 0 {
			response["status"] = status
		}
	}
	httpserver.WriteJSON(w, 200, response)
}
