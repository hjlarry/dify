package domain

// AgentCatalog contains only the public setting declarations. ID is the
// server identifier for MCP, whose persisted reference can also be a row ID.
type AgentCatalog struct {
	ID      string
	Actions []AgentAction
}
type AgentAction struct {
	Name       string
	Parameters []AgentParameter
}
type AgentParameter struct {
	Name, Form, Type   string
	Multiple, Required bool
	Default            any
	ShowOn             []AgentCondition `json:"show_on"`
	Options            []struct {
		Value  string
		ShowOn []AgentCondition `json:"show_on"`
	}
}
type AgentCondition struct {
	Variable, Value string
}

func ToolObjects(raw any) []Object {
	if values, ok := raw.([]Object); ok {
		return values
	}
	values, _ := raw.([]any)
	items := make([]Object, 0, len(values))
	for _, v := range values {
		if o, ok := v.(Object); ok {
			items = append(items, o)
		}
	}
	return items
}

func (p ToolProvider) AgentChoices() []Object {
	name := p.ID.Name
	var plugin any
	if p.ID.Plugin != "" {
		name = p.ID.String()
		plugin = p.ID.Plugin
	}
	meta, _ := p.Declaration["identity"].(Object)
	tools := ToolObjects(p.Declaration["tools"])
	label := func(value, defaultLabel any) any {
		if dict, ok := value.(Object); ok {
			if s, ok := dict["en_US"].(string); ok {
				return s
			}
		}
		return defaultLabel
	}
	result := []Object{{"id": name + "/*", "granularity": "provider", "name": label(meta["label"], name),
		"description": label(meta["description"], nil), "provider": name, "provider_id": nil, "plugin_id": plugin, "tools_count": len(tools)}}
	for _, tool := range tools {
		identity, _ := tool["identity"].(Object)
		op, _ := identity["name"].(string)
		if op == "" {
			continue
		}
		result = append(result, Object{"id": name + "/" + op, "granularity": "tool", "name": op, "description": label(identity["label"], op),
			"provider": name, "provider_id": nil, "plugin_id": plugin, "tools_count": nil})
	}
	return result
}
