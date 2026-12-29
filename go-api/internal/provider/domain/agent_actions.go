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
	Variable string
	Value    any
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
