package domain

import (
	"cmp"
	"encoding/json"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type LoggedToolCall struct {
	Source provider.ToolRef
	Fields map[string]any
}

// Classic Agent logs have two wire formats. Function calls preserve order
// and duplicate names. Older single calls can store the entire value without
// a name wrapper, including raw text for an observation.
func (t Thought) LoggedCalls(config map[string]provider.ToolRef) []LoggedToolCall {
	if t.Tool == "" {
		return nil
	}
	names := strings.Split(t.Tool, ";")
	ordered := t.ordered(names)
	var inputs, outputs map[string]any
	if ordered == nil {
		inputs = legacyLogValues(t.Input, names, false)
		outputs = legacyLogValues(t.Observation, names, true)
	}
	out := make([]LoggedToolCall, len(names))
	for i, name := range names {
		input, output := inputs[name], outputs[name]
		meta, _ := t.Meta[name].(provider.Object)
		if ordered != nil {
			call := ordered[i]
			meta = call.Meta
			input, output = call.Input, provider.Object{}
			if call.Output != nil {
				output = *call.Output
			}
		}
		source, _ := meta["tool_config"].(provider.Object)
		kind, _ := source["tool_provider_type"].(string)
		id, _ := source["tool_provider"].(string)
		if kind == "" {
			kind = config[name].Kind
			id = cmp.Or(id, config[name].ID)
		}
		label, ok := t.Labels[name]
		if !ok {
			label = name
		}
		status := "success"
		if failure, _ := meta["error"].(string); failure != "" {
			status = "error"
		}
		cost, ok := meta["time_cost"]
		if !ok {
			cost = 0
		}
		params, ok := meta["tool_parameters"]
		if !ok {
			params = provider.Object{}
		}
		out[i] = LoggedToolCall{Source: provider.ToolRef{Kind: kind, ID: id}, Fields: provider.Object{
			"status": status, "error": meta["error"], "time_cost": cost, "tool_name": name, "tool_label": label,
			"tool_input": input, "tool_output": output, "tool_parameters": params, "tool_icon": "",
		}}
	}
	return out
}

func legacyLogValues(raw string, names []string, output bool) map[string]any {
	values := make(map[string]any, len(names))
	var value any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	valid := json.Valid([]byte(raw)) && dec.Decode(&value) == nil
	named, _ := value.(map[string]any)
	for _, name := range names {
		if item, ok := named[name]; ok {
			values[name] = item
		} else if valid && len(names) == 1 {
			values[name] = value
		} else if output && !valid && raw != "" {
			values[name] = raw
		} else {
			values[name] = map[string]any{}
		}
	}
	return values
}
