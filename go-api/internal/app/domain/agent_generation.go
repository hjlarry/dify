package domain

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// AgentConfigError is the only part of a validation failure sent back to
// the node builder. Never include model inputs, bindings or credentials.
type AgentConfigError struct {
	Location []any  `json:"loc"`
	Type     string `json:"type"`
}

func AgentGenerationErrors(config map[string]any) []AgentConfigError {
	if config["agent_node_kind"] != "dify_agent" && fmt.Sprint(config["version"]) != "2" && obj(config["agent_binding"])["binding_type"] != "roster_agent" {
		return nil
	}
	data := map[string]any{"title": "Workspace Agent"}
	maps.Copy(data, config)
	data["type"] = "agent"
	validator := nodeValidators[NodeType{"agent", "2"}]()
	found := agentSchemaErrors(validator.schema, data)
	if len(found) == 0 {
		if loc := invalidRoute(obj(data["agent_output_routes"])); loc != nil {
			found = append(found, AgentConfigError{append([]any{"agent_output_routes"}, loc...), "value_error"})
		} else if data["version"] != "2" {
			found = append(found, AgentConfigError{[]any{}, "value_error"})
		}
	}
	slices.SortStableFunc(found, func(a, b AgentConfigError) int {
		if len(a.Location) == 0 || len(b.Location) == 0 {
			return cmp.Compare(len(a.Location), len(b.Location))
		}
		return cmp.Compare(validator.order[text(a.Location[0])], validator.order[text(b.Location[0])])
	})
	job := agentGenerationJob(data)
	// Normalize on a private copy. Builder checks must not write defaults
	// into a configuration returned to the editor.
	invalid := !normalizeNodeJob(job)
	issues := agentSchemaErrors(composerValidator().Properties["node_job"], job)
	if invalid && len(issues) == 0 {
		path := []any{"declared_outputs"}
		if loc := invalidRoute(obj(job["output_routes"])); loc != nil {
			path = append([]any{"output_routes"}, loc...)
		} else {
			for i, v := range entries(job["declared_outputs"]) {
				if !normalizeOutput(obj(v)) {
					path = append(path, i)
					break
				}
			}
		}
		issues = append(issues, AgentConfigError{path, "value_error"})
	}
	return append(found, issues...)
}

func agentGenerationJob(data map[string]any) map[string]any {
	job := map[string]any{}
	if v, ok := data["agent_declared_outputs"]; ok {
		job["declared_outputs"] = v
	}
	if v, ok := data["agent_output_routes"]; ok {
		job["output_routes"] = v
	}
	raw, _ := json.Marshal(job)
	var clone map[string]any
	_ = json.Unmarshal(raw, &clone)
	return clone
}

func agentSchemaErrors(schema *jsonschema.Schema, data map[string]any) []AgentConfigError {
	err := schema.Validate(data)
	if err == nil {
		return nil
	}
	var failure *jsonschema.ValidationError
	if !errors.As(err, &failure) {
		return []AgentConfigError{{[]any{}, "value_error"}}
	}
	var result []AgentConfigError
	var walk func(*jsonschema.ValidationError)
	walk = func(v *jsonschema.ValidationError) {
		if len(v.Causes) > 0 {
			for _, c := range v.Causes {
				walk(c)
			}
			return
		}
		path := issuePath(v, data)
		add := func(kind string, tail ...any) {
			result = append(result, AgentConfigError{append(append([]any{}, path...), tail...), kind})
		}
		switch problem := v.ErrorKind.(type) {
		case *kind.Required:
			for _, key := range problem.Missing {
				add("missing", key)
			}
		case *kind.AdditionalProperties:
			for _, key := range slices.Sorted(slices.Values(problem.Properties)) {
				add("extra_forbidden", key)
			}
		case *kind.Type:
			if len(path) == 1 && path[0] == "agent_node_kind" {
				add("literal_error")
				return
			}
			switch problem.Want[0] {
			case "null":
				return
			case "object":
				add("model_type")
			case "array":
				add("list_type")
			case "boolean":
				add("bool_type")
			default:
				add(problem.Want[0] + "_type")
			}
		case *kind.Const:
			add("literal_error")
		case *kind.Enum:
			add("enum")
		case *kind.Pattern:
			add("string_pattern_mismatch")
		case *kind.MaxLength:
			add("string_too_long")
		case *kind.MinLength:
			add("string_too_short")
		default:
			add("value_error")
		}
	}
	walk(failure)
	return result
}

// DeclaresAgentOutput follows caller declarations, not the Agent's private
// configuration. A scalar or array is never traversed as an object.
func DeclaresAgentOutput(data map[string]any, parts []string) bool {
	if len(parts) == 0 || data["type"] != "agent" || fmt.Sprint(data["version"]) != "2" || data["agent_node_kind"] != "dify_agent" {
		return false
	}
	job := agentGenerationJob(data)
	if !normalizeNodeJob(job) || composerValidator().Properties["node_job"].Validate(job) != nil {
		return false
	}
	if len(parts) == 1 && (parts[0] == "text" || parts[0] == "switch" && obj(job["output_routes"])["enabled"] == true) {
		return true
	}
	outputs := entries(job["declared_outputs"])
	for i, name := range parts {
		index := slices.IndexFunc(outputs, func(x any) bool { return obj(x)["name"] == name })
		if index < 0 {
			return false
		}
		if i == len(parts)-1 {
			return true
		}
		v := obj(outputs[index])
		if v["type"] != "object" {
			return false
		}
		outputs = entries(v["children"])
	}
	return false
}
