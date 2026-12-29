package apispec

import (
	"cmp"
	"slices"
)

type fields = map[string]any

func translated(en, zh string) fields {
	return fields{"en_US": en, "zh_Hans": zh, "pt_BR": en, "ja_JP": en}
}

func parameterType(p object) string {
	if p.text("format") == "binary" {
		return "file"
	}
	schema := p.child("schema")
	t := cmp.Or(p.text("type"), schema.text("type"))
	if t == "" {
		kinds := p.list("type")
		if kinds == nil {
			kinds = schema.list("type")
		}
		for _, name := range kinds {
			if name != "null" {
				t, _ = name.(string)
				break
			}
		}
	}
	switch t {
	case "number", "integer":
		return "number"
	case "boolean":
		return "boolean"
	case "array":
		if p.child("items").text("format") == "binary" || schema.child("items").text("format") == "binary" {
			return "files"
		}
		return "array"
	}
	return "string"
}

func parameter(name string, p object, required, body bool) fields {
	description := p.text("description")
	llm := p.fields["description"]
	value := p.child("schema").fields["default"]
	if body {
		llm = description
		value = p.fields["default"]
	}
	switch value.(type) {
	case []any, object:
		value = nil
	}
	return fields{
		"name": name, "type": parameterType(p), "label": translated(name, name), "placeholder": translated(description, description),
		"human_description": translated(description, description), "llm_description": llm,
		"required": required, "default": value, "form": "llm", "multiple": false, "scope": nil, "auto_generate": nil, "template": nil,
		"min": nil, "max": nil, "precision": nil, "show_on": []any{}, "options": []any{}, "input_schema": nil,
	}
}

func (doc object) flatten(prop object) (object, error) {
	if prop.list("allOf") == nil {
		return prop, nil
	}
	var flat object
	for _, key := range prop.names {
		if key != "allOf" {
			flat.set(key, prop.fields[key])
		}
	}
	for _, raw := range prop.list("allOf") {
		part, ok := raw.(object)
		if !ok {
			return object{}, ErrSchema
		}
		base, err := doc.resolve(part)
		if err != nil {
			return object{}, err
		}
		for _, key := range base.names {
			prev, exists := flat.fields[key]
			values, isList := base.fields[key].([]any)
			if old, ok := prev.([]any); ok && isList {
				flat.set(key, append(slices.Clip(old), values...))
			} else if !exists {
				flat.set(key, base.fields[key])
			}
		}
	}
	return flat, nil
}

func (doc object) bodyParameters(body object) (object, []fields, error) {
	content := body.child("content").copy()
	var params []fields
	for _, media := range content.names {
		entry := content.child(media).copy()
		def, ok := entry.fields["schema"].(object)
		if !ok {
			continue
		}
		schema, err := doc.resolve(def)
		if err != nil {
			return object{}, nil, err
		}
		props := schema.child("properties")
		if def.text("$ref") != "" {
			schema = schema.copy()
			if len(props.names) > 0 {
				props = props.copy()
				for _, name := range props.names {
					flat, err := doc.flatten(props.child(name))
					if err != nil {
						return object{}, nil, err
					}
					props.set(name, flat)
				}
				schema.set("properties", props)
			}
			entry.set("schema", schema)
			content.set(media, entry)
		}
		for _, name := range props.names {
			params = append(params, parameter(name, props.child(name), slices.Contains(schema.list("required"), any(name)), true))
		}
	}
	if len(content.names) > 0 {
		body = body.copy()
		body.set("content", content)
	}
	return body, params, nil
}

func (doc object) operationParameters(op *object) ([]fields, error) {
	params := []fields{}
	if raw, exists := op.fields["parameters"]; exists {
		input, ok := raw.([]any)
		if !ok {
			return nil, ErrSchema
		}
		resolved := make([]any, 0, len(input))
		for _, value := range input {
			item, ok := value.(object)
			if !ok {
				return nil, ErrSchema
			}
			p, err := doc.resolve(item)
			if err != nil || p.text("name") == "" {
				return nil, ErrSchema
			}
			resolved = append(resolved, p)
			params = append(params, parameter(p.text("name"), p, p.fields["required"] == true, false))
		}
		op.set("parameters", resolved)
	}
	if body, ok := op.fields["requestBody"].(object); ok {
		resolved, fields, err := doc.bodyParameters(body)
		if err != nil {
			return nil, err
		}
		op.set("requestBody", resolved)
		params = append(params, fields...)
	}
	return params, nil
}
