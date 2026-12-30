package fragment

import (
	"maps"
	"slices"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
)

// Catalog contains Studio's release defaults with the host's HTTP limits.
type Catalog map[string]Object

func (c Catalog) defaults(kind string) Object {
	if kind == "human-input" {
		// The release's latest defaults also include v2 delivery fields. Retain
		// only those shared with the supported v1 form.
		return Object{"desc": nil, "error_strategy": nil, "default_value": nil,
			"retry_config": Object{"max_retries": 0, "retry_interval": 0, "retry_enabled": false},
			"form_content": "", "inputs": []any{}, "user_actions": []any{}, "timeout": 36, "timeout_unit": "hour"}
	}
	if d := obj(c[kind]["config"]); d != nil {
		return obj(cloneValue(d))
	}
	return Object{}
}

func (c Catalog) Describe(kind string) Object {
	t, ok := nodeTypes[kind]
	if !ok {
		return Object{"error": "Unsupported node type"}
	}
	var schema Object
	if err := decode(t.Schema(), &schema); err != nil {
		return Object{"error": "Unsupported node type"}
	}
	keys := editable(t)
	allowed := func(name string) bool { return slices.Contains(keys, name) }
	props := obj(schema["properties"])
	maps.DeleteFunc(props, func(key string, _ any) bool { return !allowed(key) })
	if req := list(schema["required"]); req != nil {
		schema["required"] = slices.DeleteFunc(req, func(v any) bool { return !allowed(text(v)) })
	}
	defaults := c.defaults(t.Type)
	app.CompleteNodeConfig(t.Type, defaults)
	maps.DeleteFunc(defaults, func(key string, _ any) bool { return !allowed(key) })
	return Object{"schema": schema, "defaults": defaults}
}
