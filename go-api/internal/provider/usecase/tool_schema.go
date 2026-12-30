package usecase

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
)

type mcpDeclaration struct {
	Name, Title, Description string
	InputSchema              struct {
		Type       string
		Properties map[string]Object
		Required   []string
	}
	OutputSchema Object
}

func (t mcpDeclaration) parameters() []Object {
	params := make([]Object, 0, len(t.InputSchema.Properties))
	for _, key := range slices.Sorted(maps.Keys(t.InputSchema.Properties)) {
		prop := t.InputSchema.Properties[key]
		kinds := domain.MCPInputTypes(prop)
		kind := "string"
		if len(kinds) != 0 {
			kind = kinds[0]
		}
		description, _ := prop["description"].(string)
		param := Object{
			"name": key, "type": kind, "form": "llm", "required": slices.Contains(t.InputSchema.Required, key),
			"label": localized(key), "human_description": localized(description), "llm_description": description,
		}
		if len(kinds) > 1 || kind == "array" || kind == "object" {
			param["input_schema"] = prop
		}
		params = append(params, param)
	}

	return params
}

func mcpTools(p domain.StoredProvider) []Object {
	var entries []mcpDeclaration
	if json.Unmarshal([]byte(p.MCP.Tools), &entries) != nil {
		return []Object{}
	}
	tools := make([]Object, 0, len(entries))
	for _, t := range entries {
		if t.Name == "" || t.InputSchema.Type != "object" {
			continue
		}
		params := t.parameters()
		if t.OutputSchema == nil {
			t.OutputSchema = Object{}
		}
		tools = append(tools, Object{
			"name": t.Name, "author": p.Author, "label": localized(cmp.Or(t.Title, t.Name)),
			"description": localized(t.Description), "parameters": params, "labels": []string{}, "output_schema": t.OutputSchema,
		})
	}
	return tools
}

var workflowInputKinds = map[string]string{
	"text-input": "string", "paragraph": "string", "number": "number", "select": "select",
	"checkbox": "boolean", "file": "file", "file-list": "files", "json_object": "object",
}

func workflowTool(p domain.StoredProvider) (Object, bool) {
	var graph struct {
		Nodes []struct {
			Data struct {
				Type               string
				Variables, Outputs json.RawMessage
			}
		}
	}
	var config []struct{ Name, Description, Form string }
	var features struct {
		Upload struct{ Enabled bool } `json:"file_upload"`
	}
	w := p.Workflow
	if json.Unmarshal([]byte(w.Graph), &graph) != nil || json.Unmarshal([]byte(w.Parameters), &config) != nil {
		return nil, false
	}
	if w.Features != "" && json.Unmarshal([]byte(w.Features), &features) != nil {
		return nil, false
	}
	inputs := map[string]Object{}
	outputs := Object{}
	for _, node := range graph.Nodes {
		switch node.Data.Type {
		case "start":
			var vars []Object
			if len(node.Data.Variables) > 0 && json.Unmarshal(node.Data.Variables, &vars) != nil {
				return nil, false
			}
			for _, variable := range vars {
				name, _ := variable["variable"].(string)
				inputs[name] = variable
			}
		case "end":
			var ends []struct {
				Variable  string
				ValueType string `json:"value_type"`
			}
			if len(node.Data.Outputs) > 0 && json.Unmarshal(node.Data.Outputs, &ends) != nil {
				return nil, false
			}
			for _, out := range ends {
				switch out.Variable {
				case "", "json", "text", "files":
					continue
				}
				kind := cmp.Or(out.ValueType, "any")
				if strings.HasPrefix(kind, "Array[") {
					kind = strings.ToLower(kind)
				}
				outputs[out.Variable] = Object{"type": kind, "description": ""}
			}
		}
	}
	params := make([]Object, 0, len(config))
	for _, field := range config {
		v, ok := inputs[field.Name]
		kind, label, required := "files", field.Name, false
		options := []Object{}
		if ok {
			typ, _ := v["type"].(string)
			kind = workflowInputKinds[typ]
			if kind == "" {
				return nil, false
			}
			if name, _ := v["label"].(string); name != "" {
				label = name
			}
			required, _ = v["required"].(bool)
			if kind == "select" {
				values, _ := v["options"].([]any)
				for _, value := range values {
					if opt, ok := value.(string); ok {
						options = append(options, Object{"label": localized(opt), "value": opt})
					}
				}
			}
		} else if !features.Upload.Enabled {
			return nil, false
		}
		params = append(params, Object{
			"name": field.Name, "label": localized(label), "required": required, "form": field.Form, "type": kind,
			"human_description": localized(field.Description), "llm_description": field.Description,
			"default": v["default"], "options": options, "placeholder": localized(""),
		})
	}
	return Object{
		"author": p.Author, "name": p.Name, "label": localized(p.Label), "description": localized(p.Description),
		"parameters": params, "labels": append([]string{}, p.Labels...), "output_schema": Object{"type": "object", "properties": outputs},
	}, true
}
