package generation

import (
	"encoding/json"

	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Builder replies own only the semantic fields. The canvas wrapper and
// immutable plan identity are added after every builder has succeeded.
func ConfigIssue(stage, kind string, reply Object) *Issue {
	raw, ok := reply["config"]
	if !ok {
		return schemaIssue(stage, "missing 'config' object")
	}
	config := obj(raw)
	if config == nil {
		return schemaIssue(stage, "'config' must be an object, got "+jsonType(raw))
	}
	if _, exists := config["data"]; exists {
		return schemaIssue(stage, "'config.data' is a canvas wrapper; put the node's configuration fields directly in 'config'.")
	}
	switch kind {
	case "template-transform":
		if _, ok := config["template"].(string); !ok {
			return schemaIssue(stage, "Template 'template' must be a string")
		}
	case "agent":
		if issues := app.AgentGenerationErrors(config); len(issues) > 0 {
			raw, _ := json.Marshal(issues)
			return schemaIssue(stage, "native Agent config errors: "+pyjson.Format(raw, true))
		}
	}
	return nil
}

func TemplateSyntaxIssue(stage string) *Issue {
	return schemaIssue(stage, "Template must use valid Jinja syntax: reference declared variables[].variable as {{ alias }}, not Dify {{#node.variable#}} placeholders.")
}
