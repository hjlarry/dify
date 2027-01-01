package domain

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// Values preserves explicitly-set author fields, especially the difference
// between an omitted default and an intentional JSON null.
type ExternalJob struct {
	Task   string
	Fields []ExternalOutput
	Policy ExternalPolicy
	Values map[string]any
}

func externalDeclaration(d map[string]any, item bool, depth int) (ExternalOutput, error) {
	fail := ExternalOutput{}
	if d == nil || depth > 32 || !onlyKeys(d, "name", "type", "required", "description", "children", "array_item", "default_value", "failure_strategy", "id", "file", "check") {
		return fail, ErrExternalInput
	}
	field := ExternalOutput{Name: text(d["name"]), Kind: text(d["type"]), Required: true, Children: []ExternalOutput{}}
	if field.Name == "" && item {
		field.Name = "item"
	}
	if r, ok := d["required"]; ok {
		flag, ok := r.(bool)
		if !ok {
			return fail, ErrExternalInput
		}
		field.Required = flag
	}
	if d["children"] != nil {
		children, ok := d["children"].([]any)
		if !ok || len(children) > 0 && field.Kind != "object" {
			return fail, ErrExternalInput
		}
		for _, value := range children {
			child, err := externalDeclaration(obj(value), false, depth+1)
			if err != nil {
				return fail, err
			}
			field.Children = append(field.Children, child)
		}
	}
	if d["array_item"] != nil {
		child, err := externalDeclaration(obj(d["array_item"]), true, depth+1)
		if err != nil || field.Kind != "array" || child.Kind == "array" {
			return fail, ErrExternalInput
		}
		field.Item = &child
	}
	strategy := obj(d["failure_strategy"])
	if obj(strategy["retry"])["enabled"] == true || obj(d["check"])["enabled"] == true {
		return fail, ErrExternalInput
	}
	for _, v := range obj(d["file"]) {
		if v != nil && v != "" && v != false {
			return fail, ErrExternalInput
		}
	}
	field.Default, field.HasDefault = d["default_value"]
	switch strategy["on_failure"] {
	case "default_value":
		field.HasDefault = true
		field.Default = strategy["default_value"]
	case nil, "stop":
	default:
		return fail, ErrExternalInput
	}
	return field, nil
}

func ParseExternalJob(data map[string]any) (ExternalJob, error) {
	j := ExternalJob{Values: map[string]any{"schema_version": 1}, Policy: DefaultExternalPolicy()}
	if obj(data["retry_config"])["retry_enabled"] == true {
		return j, Invalid("External business execution cannot use generic node retries.")
	}
	if task, set := data["agent_task"]; set {
		value, ok := task.(string)
		if !ok {
			return j, ErrExternalInput
		}
		j.Task = value
		j.Values["agent_task"] = value
	}
	if wait, set := data["external_wait"]; set {
		config := struct {
			Enabled bool `json:"enabled"`
			ExternalPolicy
		}{Enabled: true, ExternalPolicy: j.Policy}
		raw, _ := json.Marshal(wait)
		d := json.NewDecoder(bytes.NewReader(raw))
		d.DisallowUnknownFields()
		if wait == nil || d.Decode(&config) != nil || config.Wait == nil || config.Validate() != nil {
			return j, ErrExternalInput
		}
		if !config.Enabled {
			config.Wait = nil
		}
		j.Policy = config.ExternalPolicy
		j.Values["external_wait"] = wait
	}
	if outputs, set := data["agent_declared_outputs"]; set {
		declarations, ok := outputs.([]any)
		if !ok {
			return j, ErrExternalInput
		}
		for _, entry := range declarations {
			field, err := externalDeclaration(obj(entry), false, 0)
			if err != nil {
				return j, err
			}
			j.Fields = append(j.Fields, field)
		}
		j.Values["agent_declared_outputs"] = outputs
	}
	if len(j.Fields) == 0 {
		j.Fields = ExternalTextOutput()
	}
	if err := ValidateExternalOutputs(j.Fields); err != nil {
		return j, err
	}
	for _, item := range entries(data["default_value"]) {
		m := obj(item)
		ok := false
		for _, field := range j.Fields {
			if field.Name == m["key"] && !field.hasFile() {
				ok = true
				break
			}
		}
		if !ok {
			return j, ErrExternalInput
		}
	}
	return j, nil
}

func (j ExternalJob) Matches(data []byte) bool {
	var stored map[string]any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if dec.Decode(&stored) != nil || stored == nil || len(stored) == 0 || !onlyKeys(stored, "schema_version", "agent_task", "agent_declared_outputs", "external_wait") {
		return false
	}
	if v, ok := stored["schema_version"]; ok && v != json.Number("1") {
		return false
	}
	other, err := ParseExternalJob(stored)
	return err == nil && j.Task == other.Task && reflect.DeepEqual(j.Policy, other.Policy) && reflect.DeepEqual(j.Fields, other.Fields)
}

func (j ExternalJob) Revision(raw []byte, epoch string) (string, error) {
	if !j.Matches(raw) || strings.TrimSpace(j.Task) == "" || epoch == "" {
		return "", ErrExternalConflict
	}
	var values map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&values); err != nil {
		return "", err
	}
	var key strings.Builder
	if err := pyjson.SortedASCII(&key, map[string]any{"job": values, "epoch": epoch}); err != nil {
		return "", err
	}
	return ExternalDigest(key.String()), nil
}
