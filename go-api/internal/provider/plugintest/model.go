package plugintest

import (
	"net/http"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

const (
	Provider   = "langgenius/demo/demo"
	Identifier = "langgenius/demo:1.0.0@unit"
)

// Model handles the discovery, validation, schema and LLM subset used by
// credential and application journey tests. Unknown routes belong to the caller.
func Model(w http.ResponseWriter, c Call) bool {
	return Models(w, c)
}

// Models adds test declarations alongside the standard language model.
func Models(w http.ResponseWriter, c Call, extra ...domain.Object) bool {
	obj := func(k string) domain.Object { return domain.Object{"en_US": k, "zh_Hans": k} }
	schema := domain.Object{"credential_form_schemas": []any{
		domain.Object{"variable": "api_key", "label": obj("API key"), "type": "secret-input", "required": true},
		domain.Object{"variable": "endpoint", "label": obj("Endpoint"), "type": "text-input", "required": false},
	}}
	model := domain.Object{"model": "test-chat", "model_type": "llm", "fetch_from": "predefined-model", "label": obj("Chat"),
		"model_properties": domain.Object{"mode": "chat", "context_size": 8192}, "features": []string{"tool-call"}, "parameter_rules": []any{domain.Object{"name": "temperature", "type": "float", "default": 0.7}}}
	data, _ := c.Body["data"].(domain.Object)
	switch c.Path {
	case "management/models":
		types := []string{"llm"}
		for _, item := range extra {
			if kind, ok := item["model_type"].(string); ok {
				types = append(types, kind)
			}
		}
		decl := domain.Object{"provider": "demo", "label": obj("Demo"), "supported_model_types": types, "configurate_methods": []string{"predefined-model", "customizable-model"}, "models": append([]domain.Object{model}, extra...), "provider_credential_schema": schema, "model_credential_schema": schema}
		Reply(w, []domain.Object{{"tenant_id": c.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": Identifier, "declaration": decl, "installation_source": "marketplace"}})
	case "management/models/bindings":
		Reply(w, []domain.Object{{"provider": "demo", "plugin_id": "langgenius/demo", "installation_id": "installation", "plugin_unique_identifier": Identifier, "source": "marketplace", "runtime_type": "local", "version": "1.0.0"}})
	case "dispatch/model/validate_provider_credentials", "dispatch/model/validate_model_credentials":
		credentials, _ := data["credentials"].(domain.Object)
		secret, _ := credentials["api_key"].(string)
		Send(w, domain.Object{"result": secret != "" && secret != "invalid"})
	case "dispatch/model/schema":
		model["model"] = data["model"]
		Send(w, domain.Object{"model_schema": model})
	case "dispatch/llm/num_tokens":
		messages, _ := data["prompt_messages"].([]any)
		Send(w, domain.Object{"num_tokens": len(messages) * 2})
	case "dispatch/llm/invoke":
		Send(w, Delta(0, "hello", "", nil))
		Send(w, Delta(1, " world", "stop", domain.Object{"prompt_tokens": 5, "completion_tokens": 2, "total_tokens": 7}))
	default:
		return false
	}
	return true
}
