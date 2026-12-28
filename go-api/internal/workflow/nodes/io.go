// Package nodes binds the retained Dify node formats to engine executors.
package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// Start makes the root form and namespaced bootstrap values available to
// legacy selectors. Only the form fields belong in the node's inputs.
func Start(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	inputs := in.Variables.ByPrefix(in.Node.ID)
	variables, _ := in.Node.Data()["variables"].([]any)
	for _, raw := range variables {
		v, _ := raw.(engine.Fields)
		if v["type"] != "json_object" {
			continue
		}
		key, _ := v["variable"].(string)
		if err := validateObject(key, inputs[key], v); err != nil {
			return engine.Result{Inputs: inputs}, err
		}
	}
	outputs := engine.Fields{}
	var order []string
	for _, w := range in.Variables.OrderedEntries() {
		name := w.Selector[1]
		if w.Selector[0] != in.Node.ID {
			name = w.Selector[0] + "." + name
		}
		if _, seen := outputs[name]; !seen {
			order = append(order, name)
		}
		outputs[name] = w.Value.Raw()
	}
	for k, v := range inputs {
		outputs[k] = v
	}
	return engine.Result{Inputs: inputs, Outputs: outputs, Order: order}, nil
}

func validateObject(key string, raw any, v engine.Fields) error {
	if raw == nil && v["required"] == true {
		return &engine.NodeError{Type: "ValueError", Message: key + " is required in input form"}
	}
	switch val := raw.(type) {
	case nil:
		return nil
	case string:
		if val == "" {
			return nil
		}
	case int64:
		if val == 0 {
			return nil
		}
	case float64:
		if val == 0 {
			return nil
		}
	case bool:
		if !val {
			return nil
		}
	case []any:
		if len(val) == 0 {
			return nil
		}
	case engine.Fields:
		if len(val) == 0 || v["json_schema"] == nil {
			return nil
		}
		raw := v["json_schema"]
		if str, ok := raw.(string); ok {
			if strings.TrimSpace(str) == "" {
				return nil
			}
			var object engine.Fields
			if json.Unmarshal([]byte(str), &object) != nil || object == nil {
				return fmt.Errorf("invalid JSON schema for %q", key)
			}
			raw = object
		}
		schema, err := compileSchema(raw)
		if err != nil {
			return fmt.Errorf("invalid JSON schema for %q: %w", key, err)
		}
		if err = schema.Validate(val); err != nil {
			return &engine.NodeError{Type: "ValueError", Message: fmt.Sprintf("JSON object for '%s' does not match schema: %s", key, err)}
		}
		return nil
	}
	return &engine.NodeError{Type: "TypeError", Message: fmt.Sprintf("JSON object for '%s' must be an object", key)}
}

// End keeps the first position but uses the last value for a repeated name.
// A missing selector is an explicit null in the response.
func End(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
	outputs := engine.Fields{}
	var order []string
	for _, part := range in.Node.Template() {
		if part.Selector == nil {
			continue
		}
		if _, seen := outputs[part.Variable]; !seen {
			order = append(order, part.Variable)
		}
		v, _ := in.Variables.Get(part.Selector)
		outputs[part.Variable] = v.Raw()
	}
	return engine.Result{Inputs: outputs, Outputs: outputs, Order: order}, nil
}

// Resolve local references but never fetch an app-supplied URL or file.
func compileSchema(raw any) (*jsonschema.Schema, error) {
	const resource = "urn:dify:input"
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft7)
	c.UseLoader(jsonschema.SchemeURLLoader{})
	if err := c.AddResource(resource, raw); err != nil {
		return nil, err
	}
	return c.Compile(resource)
}
