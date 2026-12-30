package domain

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

func (p Publication) Ready() bool {
	switch p.Mode {
	case "workflow", "advanced-chat":
		return p.Workflow != "" && p.Graph != ""
	case "chat", "agent-chat":
		return p.ModelConfig != ""
	}
	return false
}

type inputField struct {
	Type, Variable string
	Required       bool
	Options        []string
	Schema         map[string]any `json:"json_schema"`
}

func (p Publication) fields() ([]inputField, error) {
	if p.Mode == "workflow" || p.Mode == "advanced-chat" {
		var graph struct {
			Nodes []struct {
				Data struct {
					Type      string
					Variables json.RawMessage
				}
			}
		}
		if err := json.Unmarshal([]byte(p.Graph), &graph); err != nil {
			return nil, err
		}
		for _, node := range graph.Nodes {
			if node.Data.Type == "start" && len(node.Data.Variables) > 0 {
				var fields []inputField
				dec := json.NewDecoder(bytes.NewReader(node.Data.Variables))
				dec.UseNumber()
				err := dec.Decode(&fields)
				return fields, err
			}
		}
		return nil, nil
	}
	var form []map[string]json.RawMessage
	if p.Form == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(p.Form), &form); err != nil {
		return nil, err
	}
	out := make([]inputField, 0, len(form))
	for _, item := range form {
		var field inputField
		var typ string
		if v, ok := item["type"]; ok {
			if err := json.Unmarshal(v, &typ); err != nil {
				return nil, err
			}
		} else if len(item) == 1 {
			for name := range item {
				typ = name
			}
		}
		if err := json.Unmarshal(item[typ], &field); err != nil {
			return nil, err
		}
		field.Type = typ
		out = append(out, field)
	}
	return out, nil
}

func (p Publication) Tools(version string) (View, error) {
	fields, err := p.fields()
	if err != nil {
		return nil, errors.New("Invalid user_input_form")
	}
	descriptions := map[string]any{}
	if err = json.Unmarshal([]byte(p.Parameters), &descriptions); err != nil {
		return nil, errors.New("Invalid server parameters")
	}
	props := View{}
	required := []string{}
	if p.Mode != "workflow" {
		props["query"] = View{"type": "string", "description": "User Input/Question content"}
		required = append(required, "query")
	}
	for _, f := range fields {
		name := f.Variable
		desc, _ := descriptions[name].(string)
		item := View{"description": desc}
		switch f.Type {
		case "file", "file-list", "external_data_tool":
			continue
		case "text-input", "paragraph":
			item["type"] = "string"
		case "select":
			if f.Options == nil {
				f.Options = []string{}
			}
			item["type"], item["enum"] = "string", f.Options
		case "number":
			item["type"] = "number"
		case "checkbox":
			item["type"] = "boolean"
		case "json_object":
			item["type"] = "object"
			for _, k := range []string{"properties", "required", "additionalProperties"} {
				if v, ok := f.Schema[k]; ok {
					item[k] = v
				}
			}
		default:
			return nil, errors.New("Invalid user_input_form variable type: " + f.Type)
		}
		if name == "" {
			return nil, errors.New("Invalid user_input_form")
		}
		if f.Required {
			required = append(required, name)
		}
		props[name] = item
	}
	tool := View{"name": p.Name, "description": p.Description, "inputSchema": View{"type": "object", "properties": props, "required": required}}
	if version >= mcp.Latest {
		tool["title"], tool["outputSchema"] = p.Name, View{"type": "object"}
	}
	return View{"tools": []View{tool}}, nil
}
