package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// ProviderForm matches Graphon's credential schema validator. Conditions use the
// submitted values before defaults, and the last matching variant wins. Callers
// still use all declared secret names for storage and masking.
func ProviderForm(input Credentials, fields []Field, modelType string) (Credentials, error) {
	active := make(map[string]Field, len(fields))
	for _, f := range fields {
		show, err := f.visible(input, modelType)
		if err != nil {
			return nil, err
		}
		if show {
			active[f.Key] = f
		}
	}
	values := Credentials{}
	for key, f := range active {
		value := input[key]
		if value == nil || value == "" || value == false {
			if f.Required {
				return nil, ErrValidation
			}
			if f.Default != nil && f.Default != "" {
				values[key] = f.Default
			}
			continue
		}
		text, ok := value.(string)
		if !ok {
			return nil, ErrValidation
		}
		if raw, ok := f.schema["max_length"].(json.Number); ok {
			n, err := raw.Int64()
			if err != nil {
				return nil, ErrProtocol
			}
			if n > 0 && int64(utf8.RuneCountInString(text)) > n {
				return nil, ErrValidation
			}
		}
		switch f.schema["type"] {
		case "select", "radio":
			options, _ := f.schema["options"].([]any)
			valid := len(options) == 0
			for _, raw := range options {
				option, _ := raw.(Object)
				if option["value"] == text {
					valid = true
					break
				}
			}
			if !valid {
				return nil, ErrValidation
			}
		case "switch":
			switch strings.ToLower(text) {
			case "true":
				value = true
			case "false":
				continue
			default:
				return nil, ErrValidation
			}
		}
		values[key] = value
	}
	return values, nil
}

func (f Field) visible(input Credentials, modelType string) (bool, error) {
	conditions, ok := f.schema["show_on"].([]any)
	if !ok && f.schema["show_on"] != nil {
		return false, ErrProtocol
	}
	for _, raw := range conditions {
		condition, _ := raw.(Object)
		key, _ := condition["variable"].(string)
		expected, ok := condition["value"].(string)
		if key == "" || !ok {
			return false, ErrProtocol
		}
		actual := input[key]
		if key == "__model_type" {
			actual = modelType
		}
		if actual != expected {
			return false, nil
		}
	}
	return true, nil
}
