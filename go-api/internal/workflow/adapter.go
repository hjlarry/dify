package workflow

import (
	"encoding/json"
	"strings"
)

func renameField(m map[string]any, old, current string) {
	if v := m[old]; v != nil {
		if _, exists := m[current]; !exists {
			m[current] = v
		}
	}
	delete(m, old)
}

func adaptRecipients(data map[string]any) {
	methods, _ := data["delivery_methods"].([]any)
	for _, item := range methods {
		method, _ := item.(map[string]any)
		if method["type"] != "email" {
			continue
		}
		cfg, _ := method["config"].(map[string]any)
		recipients, _ := cfg["recipients"].(map[string]any)
		renameField(recipients, "whole_workspace", "include_bound_group")
		items, _ := recipients["items"].([]any)
		for _, v := range items {
			user, _ := v.(map[string]any)
			renameField(user, "user_id", "reference_id")
		}
	}
}

func isSelector(m map[string]any) bool {
	_, app := m["app_id"].(string)
	_, provider := m["provider"].(string)
	_, model := m["model"].(string)
	_, kind := m["model_type"].(string)
	return app || provider && model && kind
}

func adaptTool(data map[string]any) {
	params, _ := data["tool_parameters"].(map[string]any)
	config, _ := data["tool_configurations"].(map[string]any)
	for _, m := range []map[string]any{params, config} {
		for k, v := range m {
			field, _ := v.(map[string]any)
			list, ok := field["value"].([]any)
			if field["type"] == "variable" && (field["value"] == "" || ok && len(list) == 0) {
				delete(m, k)
			}
		}
	}
	// Legacy editor configurations double as parameters. An explicitly saved
	// parameter always wins, while the configuration retains primitive values.
	for key, v := range config {
		field, ok := v.(map[string]any)
		if !ok {
			continue
		}
		input := field["value"]
		selection, _ := input.(map[string]any)
		if !isSelector(selection) && isSelector(field) {
			delete(field, "type")
			delete(field, "value")
			selection = field
		}
		switch {
		case isSelector(selection):
			field = map[string]any{"type": "constant", "value": selection}
			delete(config, key)
		case field["type"] == "variable":
			delete(config, key)
			if items, ok := input.([]any); ok {
				parts := make([]string, 0, len(items))
				for _, item := range items {
					s, ok := item.(string)
					if !ok {
						break
					}
					parts = append(parts, s)
				}
				if len(parts) == len(items) {
					config[key] = "{{#" + strings.Join(parts, ".") + "#}}"
				}
			}
		case field["type"] == "constant" || field["type"] == "mixed":
			switch input.(type) {
			case string, float64, json.Number, bool:
				config[key] = input
			default:
				delete(config, key)
			}
		default:
			continue
		}
		if params == nil {
			params = map[string]any{}
			data["tool_parameters"] = params
		}
		if _, ok := params[key]; !ok {
			params[key] = field
		}
	}
}
