package domain

// OpenInputSchema projects only supported form fields. A missing publication
// has no required inputs, unlike a published workflow with an empty form.
func OpenInputSchema(mode string, parameters View) View {
	properties := View{}
	required := []string{}
	schema := View{"$schema": "https://json-schema.org/draft/2020-12/schema", "type": "object", "properties": properties, "required": required}
	if parameters == nil {
		return schema
	}
	switch mode {
	case "chat", "advanced-chat", "agent-chat":
		properties["query"] = View{"type": "string", "minLength": 1}
		required = append(required, "query")
	}
	inputs := View{}
	mandatory := []string{}
	form, _ := parameters["user_input_form"].([]any)
	for _, raw := range form {
		row := obj(raw)
		if len(row) != 1 {
			continue
		}
		for kind, body := range row {
			field := obj(body)
			name := text(field["variable"])
			if name == "" {
				continue
			}
			value := openVariable(kind, field)
			if value == nil {
				continue
			}
			label := text(field["label"])
			if label == "" {
				label = name
			}
			value["title"] = label
			inputs[name] = value
			if field["required"] == true {
				mandatory = append(mandatory, name)
			}
		}
	}
	properties["inputs"] = View{"type": "object", "properties": inputs, "required": mandatory, "additionalProperties": false}
	schema["required"] = append(required, "inputs")
	return schema
}

func openVariable(kind string, field map[string]any) View {
	switch kind {
	case "text-input", "paragraph":
		out := View{"type": "string"}
		if limit, ok := field["max_length"].(float64); ok && limit > 0 && float64(int(limit)) == limit {
			out["maxLength"] = int(limit)
		}
		return out
	case "select":
		options, _ := field["options"].([]any)
		if options == nil {
			options = []any{}
		}
		return View{"type": "string", "enum": options}
	case "number":
		return View{"type": "number"}
	case "file", "file-list":
		file := View{"type": "object", "properties": View{
			"type": View{"type": "string"}, "transfer_method": View{"type": "string"},
			"url": View{"type": "string"}, "upload_file_id": View{"type": "string"},
		}, "additionalProperties": true}
		if kind == "file-list" {
			return View{"type": "array", "items": file}
		}
		return file
	}
	return nil
}
