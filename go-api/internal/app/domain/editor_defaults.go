package domain

import (
	"encoding/json"
	"maps"
	"slices"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

// editorData mirrors 1.21.1's fill_node_data. It only supplies absent fields:
// an explicit null, a legacy field, or an unknown node must survive a round trip.
// All writes are to copies because the same graph is also used for export.
func editorData(data map[string]any) map[string]any {
	if data == nil {
		return map[string]any{}
	}
	out := maps.Clone(data)
	typ := text(out["type"])
	set := func(key string, value any) {
		if _, ok := out[key]; !ok {
			out[key] = value
		}
	}
	fill := func(raw any, defaults map[string]any, required []string) any {
		item, ok := raw.(map[string]any)
		if !ok {
			return raw
		}
		for _, key := range required {
			if item[key] == nil {
				return raw
			}
		}
		result := maps.Clone(defaults)
		maps.Copy(result, item)
		return result
	}
	object := func(key string, defaults map[string]any, required ...string) {
		if value, ok := out[key]; ok {
			out[key] = fill(value, defaults, required)
		}
	}
	list := func(key string, defaults map[string]any, required ...string) {
		if items, ok := out[key].([]any); ok {
			next := slices.Clone(items)
			for i, item := range next {
				next[i] = fill(item, defaults, required)
			}
			out[key] = next
		}
	}
	switch typ {
	case "start":
		set("variables", []any{})
		list("variables", map[string]any{"description": "", "required": false, "hide": false, "default": nil, "max_length": nil,
			"options": []any{}, "allowed_file_types": []any{}, "allowed_file_extensions": []any{}, "allowed_file_upload_methods": []any{}, "json_schema": nil}, "variable", "label", "type")
	case "end":
		set("outputs", []any{})
		list("outputs", map[string]any{"value_type": "any"}, "variable", "value_selector")
	case "if-else":
		if conditions, ok := out["conditions"]; ok {
			op := text(out["logical_operator"])
			if op == "" {
				op = "and"
			}
			set("cases", []any{map[string]any{"case_id": "true", "logical_operator": op, "conditions": conditions}})
		}
		set("cases", []any{})
	case "code", "template-transform":
		set("variables", []any{})
	case "http-request":
		set("body", map[string]any{"type": "none", "data": []any{}})
		object("body", map[string]any{"data": []any{}}, "type")
		object("authorization", map[string]any{"config": nil}, "type")
		object("timeout", map[string]any{"connect": nil, "read": nil, "write": nil})
	case "tool":
		set("tool_parameters", map[string]any{})
		set("tool_configurations", map[string]any{})
		object("end_user_auth", map[string]any{"allowed_credential_types": nil, "oauth_client_type": nil, "purpose": nil})
	case "loop":
		set("break_conditions", []any{})
		list("break_conditions", map[string]any{"value": nil, "sub_variable_condition": nil}, "variable_selector", "comparison_operator")
	case "human-input":
		set("delivery_methods", []any{})
		set("user_actions", []any{})
		set("inputs", []any{})
		list("user_actions", map[string]any{"button_style": "default"}, "id", "title")
	case "llm":
		object("prompt_config", map[string]any{"jinja2_variables": []any{}})
		object("prompt_template", map[string]any{"edition_type": nil, "jinja2_text": nil}, "text")
		object("context", map[string]any{"variable_selector": nil}, "enabled")
	case "question-classifier":
		list("classes", map[string]any{"label": ""}, "id", "name")
	case "parameter-extractor":
		list("parameters", map[string]any{"options": nil}, "name", "type", "description", "required")
	case "knowledge-retrieval-v2":
		object("metadata_model_config", map[string]any{"completion_params": map[string]any{}}, "provider", "name", "mode")
		object("metadata_filtering_conditions", map[string]any{"logical_operator": "and", "conditions": []any{}})
		if filters := obj(out["metadata_filters"]); filters != nil {
			if aliases, err := knowledge.SpaceFilters(filters); err == nil {
				maps.Copy(aliases, filters)
				out["metadata_filters"] = aliases
			}
		}
	case "knowledge-retrieval":
		object("metadata_model_config", map[string]any{"completion_params": map[string]any{}}, "provider", "name", "mode")
		object("multiple_retrieval_config", map[string]any{"score_threshold": nil, "reranking_mode": "reranking_model", "reranking_enable": true, "reranking_model": nil, "weights": nil}, "top_k")
		object("metadata_filtering_conditions", map[string]any{"logical_operator": "and", "conditions": nil})
	case "list-operator":
		object("filter_by", map[string]any{"enabled": false, "conditions": []any{}})
		object("order_by", map[string]any{"enabled": false, "key": "", "value": "asc"})
		object("limit", map[string]any{"enabled": false, "size": json.Number("-1")})
		object("extract_by", map[string]any{"enabled": false, "serial": "1"})
	case "assigner":
		if out["version"] == "2" || out["version"] == json.Number("2") {
			list("items", map[string]any{"value": nil}, "variable_selector", "input_type", "operation")
		}
	case "trigger-webhook":
		for _, key := range []string{"headers", "params", "body"} {
			list(key, map[string]any{"type": "string", "required": false}, "name")
		}
	case "answer", "variable-aggregator", "loop-start", "loop-end", "iteration", "iteration-start", "document-extractor", "agent", "trigger-schedule", "trigger-plugin":
		// No type-specific defaults.
	default:
		return out
	}
	object("retry_config", map[string]any{"max_retries": json.Number("0"), "retry_interval": json.Number("0"), "retry_enabled": false})
	if typ == "llm" || typ == "question-classifier" || typ == "parameter-extractor" {
		object("model", map[string]any{"completion_params": map[string]any{}}, "provider", "name", "mode")
	}
	switch typ {
	case "llm", "question-classifier", "parameter-extractor", "agent":
		object("memory", map[string]any{"role_prefix": nil, "query_prompt_template": nil}, "window")
	}
	switch typ {
	case "llm", "question-classifier", "parameter-extractor", "knowledge-retrieval":
		object("vision", map[string]any{"enabled": false, "configs": map[string]any{"variable_selector": []any{"sys", "files"}, "detail": "high"}})
	}
	return out
}
