package fragment

import (
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

func redact(key string) bool {
	switch key {
	case "api_key", "credential_id", "password", "secret", "authorization", "headers", "cookies", "token", "plugin_unique_identifier", "paramSchemas", "parameters_schema", "output_schema":
		return true
	}
	return structural(key)
}

func sanitizeValue(value any, secrets map[string]bool, depth int) any {
	if depth > 8 {
		return "..."
	}
	switch v := value.(type) {
	case string:
		if utf8.RuneCountInString(v) > 4000 {
			return string([]rune(v)[:4000]) + "…"
		}
	case []string:
		return sanitizeValue(arrayOf(v...), secrets, depth)
	case []any:
		out := make([]any, min(64, len(v)))
		for i := range out {
			out[i] = sanitizeValue(v[i], secrets, depth+1)
		}
		return out
	case Object:
		out := Object{}
		for k, item := range v {
			if redact(k) || secrets[k] {
				continue
			}
			if k == "model" && obj(item) != nil {
				model := Object{}
				for _, field := range []string{"provider", "name", "mode", "completion_params"} {
					if p, ok := obj(item)[field]; ok && !secrets[field] {
						model[field] = sanitizeValue(p, secrets, depth+1)
					}
				}
				out[k] = model
			} else {
				out[k] = sanitizeValue(item, secrets, depth+1)
			}
		}
		return out
	}
	return value
}

// Never expose the complete data of a private draft through inspect_node.
func sanitizedConfig(data Object) Object {
	secrets := map[string]bool{}
	for _, key := range []string{"paramSchemas", "parameters_schema"} {
		for _, raw := range list(data[key]) {
			field := obj(raw)
			if field["type"] == "secret-input" {
				if name, ok := field["name"].(string); ok {
					secrets[name] = true
				}
			}
		}
	}
	result := obj(sanitizeValue(data, secrets, 0))
	if utf8.RuneCountInString(pyjson.Format([]byte(jsonText(result)), false)) <= 8000 {
		return result
	}
	compact := Object{"_truncated": true}
	for _, k := range []string{"title", "cases", "classes", "structured_output_enabled", "structured_output", "dataset_ids", "query_variable_selector", "variables", "outputs", "loop_variables", "break_conditions", "loop_count", "iterator_selector", "output_selector", "items", "user_actions", "error_strategy", "model"} {
		if v, ok := result[k]; ok {
			compact[k] = v
		}
	}
	return compact
}
