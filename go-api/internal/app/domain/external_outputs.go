package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

var (
	ErrExternalOutput    = errors.New("output_validation_failed")
	ErrExternalAmbiguous = errors.New("ambiguous_output")
	ErrExternalRequest   = errors.New("invalid_external_request")
)

type ExternalOutput struct {
	Name       string           `json:"name"`
	Kind       string           `json:"kind"`
	Required   bool             `json:"required"`
	Children   []ExternalOutput `json:"children"`
	Item       *ExternalOutput  `json:"item"`
	HasDefault bool             `json:"has_default"`
	Default    any              `json:"default"`
}

func (f *ExternalOutput) UnmarshalJSON(data []byte) error {
	type field ExternalOutput
	value := field{Required: true, Children: []ExternalOutput{}}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&value); err != nil {
		return err
	}
	*f = ExternalOutput(value)
	return nil
}

func ExternalTextOutput() []ExternalOutput {
	return []ExternalOutput{{Name: "text", Kind: "string", Required: true, Children: []ExternalOutput{}}}
}

func (f ExternalOutput) hasFile() bool {
	if f.Kind == "file" || f.Item != nil && f.Item.hasFile() {
		return true
	}
	for _, child := range f.Children {
		if child.hasFile() {
			return true
		}
	}
	return false
}

func ValidateExternalOutputs(fields []ExternalOutput) error {
	seen := map[string]bool{}
	for _, f := range fields {
		if f.Name == "" || utf8.RuneCountInString(f.Name) > 255 || seen[f.Name] {
			return ErrExternalInput
		}
		seen[f.Name] = true
		switch f.Kind {
		case "string", "number", "boolean", "file", "object":
		case "array":
			if f.Item == nil {
				return ErrExternalInput
			}
		default:
			return ErrExternalInput
		}
		if err := ValidateExternalOutputs(f.Children); err != nil {
			return err
		}
		if f.Item != nil {
			if err := ValidateExternalOutputs([]ExternalOutput{*f.Item}); err != nil {
				return err
			}
		}
		if f.HasDefault {
			if f.hasFile() {
				return ErrExternalFileDefault
			}
			if _, err := f.convert(f.Default); err != nil {
				return ErrExternalInput
			}
		}
	}
	return nil
}

// Only files materialized through Dify storage may satisfy a File output.
// A peer-supplied JSON object with the same keys is untrusted.
type StoredExternalFile map[string]any

func (f ExternalOutput) convert(value any) (any, error) {
	switch v := value.(type) {
	case StoredExternalFile:
		if f.Kind == "file" {
			return map[string]any(v), nil
		}
	case string:
		if f.Kind == "string" {
			return v, nil
		}
	case bool:
		if f.Kind == "boolean" {
			return v, nil
		}
	case float64, json.Number, int, int64:
		if f.Kind == "number" {
			return v, nil
		}
	case map[string]any:
		if f.Kind == "object" {
			if len(f.Children) == 0 {
				return v, nil
			}
			return MapExternalOutputs(f.Children, v)
		}
	case []any:
		if f.Kind == "array" && f.Item != nil {
			result := make([]any, 0, len(v))
			for _, x := range v {
				item, err := f.Item.convert(x)
				if err != nil {
					return nil, err
				}
				result = append(result, item)
			}
			return result, nil
		}
	}
	return nil, ErrExternalOutput
}

func MapExternalOutputs(fields []ExternalOutput, values map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, f := range fields {
		v, ok := values[f.Name]
		if !ok && !f.Required {
			continue
		}
		mapped, err := f.convert(v)
		if err != nil && f.HasDefault {
			mapped, err = f.convert(f.Default)
		}
		if err != nil {
			return nil, err
		}
		out[f.Name] = mapped
	}
	return out, nil
}

type ExternalPart struct {
	Artifact, Name, Group string
	Index                 int
	Data                  map[string]any
}

func (r *ExternalRun) Values(parts []ExternalPart) ([]ExternalOutput, map[string]any, map[string][]ExternalPart, error) {
	fields := r.Fields
	fileTargets := map[string]bool{}
	names := map[string]bool{}
	for _, f := range fields {
		names[f.Name] = true
		if f.Kind == "file" || f.Kind == "array" && f.Item != nil && f.Item.Kind == "file" {
			fileTargets[f.Name] = true
		}
	}
	var plain strings.Builder
	values := map[string]any{}
	files := map[string][]ExternalPart{}
	structured, hasText := false, false
	for _, part := range parts {
		v := part.Data
		if t, ok := v["text"].(string); ok {
			plain.WriteString(t)
			hasText = true
			continue
		}
		if data, ok := v["data"]; ok {
			structured = true
			obj, ok := data.(map[string]any)
			if !ok {
				return nil, nil, nil, &ExternalWireError{Code: "invalid_structured_output"}
			}
			for k, val := range obj {
				if !names[k] {
					continue
				}
				if _, dup := values[k]; dup {
					return nil, nil, nil, ErrExternalAmbiguous
				}
				values[k] = val
			}
			continue
		}
		name := part.Name
		if r.Job["overview_test_file_results"] == true {
			name = "files"
		} else {
			if name == "" && len(fileTargets) == 1 {
				for k := range fileTargets {
					name = k
				}
			}
			if !fileTargets[name] {
				return nil, nil, nil, ErrExternalAmbiguous
			}
		}
		files[name] = append(files[name], part)
	}
	if !structured && hasText {
		values["text"] = plain.String()
	}
	if r.Job["overview_test_file_results"] == true && len(files) > 0 {
		fields = []ExternalOutput{{Name: "text", Kind: "string"}, {Name: "files", Kind: "array", Required: true, Item: &ExternalOutput{Kind: "file", Name: "file", Required: true}}}
	}
	for k := range files {
		if _, exists := values[k]; exists {
			return nil, nil, nil, ErrExternalAmbiguous
		}
	}
	return fields, values, files, nil
}
