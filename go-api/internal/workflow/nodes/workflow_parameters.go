package nodes

import (
	"encoding/json"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

var workflowParameterTypes = map[string]string{"text-input": "string", "paragraph": "string", "select": "select", "number": "number", "checkbox": "boolean", "file": "file", "file-list": "files", "json_object": "object"}

type workflowParameter struct{ Name, Description, Form string }

func workflowParameters(root engine.Node, configuration, features string) ([]startField, []workflowParameter, map[string]startField, bool, error) {
	fields, err := startFields(root)
	if err != nil {
		return nil, nil, nil, false, err
	}
	var params []workflowParameter
	var cfg struct {
		Upload struct {
			Enabled bool
			Image   struct{ Enabled bool }
		} `json:"file_upload"`
	}
	if json.Unmarshal([]byte(configuration), &params) != nil || json.Unmarshal([]byte(features), &cfg) != nil {
		return nil, nil, nil, false, engine.ErrType
	}
	rules := map[string]startField{}
	for _, f := range fields {
		rules[f.Variable] = f
	}
	return fields, params, rules, cfg.Upload.Enabled || cfg.Upload.Image.Enabled, nil
}

// WorkflowDeclaration gets types, defaults and constraints from the pinned
// Start node. The provider selects which parameters the model can supply.
func WorkflowDeclaration(root engine.Node, row provider.WorkflowTool) (ToolBinding, error) {
	_, params, rules, uploads, err := workflowParameters(root, row.Parameters, row.Features)
	if err != nil {
		return ToolBinding{}, err
	}
	b := ToolBinding{Parameters: map[string]ToolParameter{}}
	declaration := []any{}
	for _, p := range params {
		f, ok := rules[p.Name]
		kind := workflowParameterTypes[f.Type]
		if !ok && uploads {
			kind = "system_files"
		}
		if _, dup := b.Parameters[p.Name]; dup || kind == "" || p.Name == "" || p.Form != "llm" && p.Form != "form" {
			return ToolBinding{}, provider.ErrInvalid
		}
		b.Parameters[p.Name] = ToolParameter{Type: kind, Required: f.Required, Default: f.Default}
		m := engine.Fields{"name": p.Name, "type": kind, "form": p.Form, "llm_description": p.Description, "required": f.Required, "default": f.Default}
		if kind == "select" {
			var options []any
			for _, value := range f.Options {
				options = append(options, engine.Fields{"value": value})
			}
			m["options"] = options
		}
		declaration = append(declaration, m)
	}
	b.Declaration = engine.Fields{"description": engine.Fields{"llm": row.Description}, "parameters": declaration}
	return b, nil
}
