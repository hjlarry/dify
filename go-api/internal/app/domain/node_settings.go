package domain

import (
	"errors"
	"maps"
	"slices"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/santhosh-tekuri/jsonschema/v6/kind"
)

// SettingError is the only part of a validation failure sent back to
// the node builder. Never include model inputs, bindings or credentials.
type SettingError struct {
	Location []any  `json:"loc"`
	Type     string `json:"type"`
}

// SettingNames is the public configuration surface of one authoring version.
func (n NodeType) SettingNames() []string {
	if factory := nodeValidators[n]; factory != nil {
		return slices.Sorted(maps.Keys(factory().schema.Properties))
	}
	return nil
}

func (n NodeType) SettingErrors(data map[string]any) []SettingError {
	factory := nodeValidators[n]
	if n == (NodeType{"agent", "2"}) && data["agent_node_kind"] == "external_a2a" {
		factory = externalNodeValidator
	}
	if factory == nil {
		return []SettingError{{[]any{"type"}, "unknown_node_type"}}
	}
	return settingErrors(factory().schema, data)
}

func settingErrors(schema *jsonschema.Schema, data map[string]any) []SettingError {
	err := schema.Validate(data)
	if err == nil {
		return nil
	}
	var failure *jsonschema.ValidationError
	if !errors.As(err, &failure) {
		return []SettingError{{[]any{}, "value_error"}}
	}
	var result []SettingError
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
			result = append(result, SettingError{append(append([]any{}, path...), tail...), kind})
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
