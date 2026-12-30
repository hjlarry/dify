package transport

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func pluginClass(v fields) bool {
	_, id := v["id"].(string)
	_, name := v["name"].(string)
	label, set := v["label"]
	_, valid := label.(string)
	return id && name && (!set || valid)
}

func pluginParameter(v fields) bool {
	name, _ := v["name"].(string)
	_, description := v["description"].(string)
	required, valid := httpserver.InputBool(v["required"])
	if !valid || !description || name == "" || name == "__reason" || name == "__is_success" {
		return false
	}
	if raw := v["options"]; raw != nil {
		if _, ok := pluginStrings(raw); !ok {
			return false
		}
	}
	v["required"] = required
	switch v["type"] {
	case "string", "number", "boolean", "bool", "select", "array[string]", "array[number]", "array[boolean]", "array[object]":
		return true
	}
	return false
}

func (a API) pluginNode(kind string) func(http.ResponseWriter, *http.Request, domain.FileOwner, fields) {
	key, check := "classes", pluginClass
	if kind == "parameter-extractor" {
		key, check = "parameters", pluginParameter
	}
	return func(w http.ResponseWriter, r *http.Request, actor domain.FileOwner, b fields) {
		query, q := b["query"].(string)
		instruction, i := b["instruction"].(string)
		model, _ := b["model"].(fields)
		raw, _ := model["provider"].(string)
		id, err := provider.ModelID(raw)
		name, _ := model["name"].(string)
		mode, _ := model["mode"].(string)
		_, hasParams := model["completion_params"]
		_, params := model["completion_params"].(fields)
		entries, ok := pluginList(b, key, true, check)
		if !q || !i || !ok || b[key] == nil || err != nil || name == "" || mode != "chat" && mode != "completion" || hasParams && !params {
			pluginResult(w, nil, provider.ErrInvalid, false)
			return
		}
		model["provider"] = id.String()
		result, err := a.Service.Workflows.RunPluginNode(r.Context(), provider.Scope{Tenant: actor.Tenant, Account: actor.User}, kind, query, instruction, model, entries)
		pluginResult(w, fields{"inputs": result.Inputs, "outputs": result.Outputs, "process_data": result.Process}, err, false)
	}
}
