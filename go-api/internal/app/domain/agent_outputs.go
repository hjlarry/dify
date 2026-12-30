package domain

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

var declaredName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Normalize the custom WorkflowNodeJobConfig validators that aren't
// represented by its JSON schema. Schema validation fills defaults last.
func normalizeNodeJob(job map[string]any) bool {
	if invalidRoute(obj(job["output_routes"])) != nil {
		return false
	}
	return normalizeJobOutputs(job)
}

func invalidRoute(routes map[string]any) []any {
	rows := entries(routes["routes"])
	seen := map[string]bool{}
	for i, row := range rows {
		id := text(obj(row)["id"])
		if strings.TrimSpace(id) == "" || id == "source" || id == "target" || id == "fail-branch" {
			return []any{"routes", i, "id"}
		}
		if seen[id] {
			return []any{}
		}
		seen[id] = true
	}
	if routes["enabled"] == true && len(rows) < 2 {
		return []any{}
	}
	return nil
}

func normalizeJobOutputs(job map[string]any) bool {
	for _, raw := range entries(job["declared_outputs"]) {
		v := obj(raw)
		if !normalizeOutput(v) {
			return false
		}
		switch v["name"] {
		case "text", "switch", "_session":
			return false
		}
		check := obj(v["check"])
		if check["enabled"] == true && (v["type"] != "file" || strings.TrimSpace(text(check["prompt"])) == "" || check["benchmark_file_ref"] == nil) {
			return false
		}
		if v["failure_strategy"] == nil {
			v["failure_strategy"] = map[string]any{}
		}
		strategy := obj(v["failure_strategy"])
		if strategy["on_failure"] == "default_value" && !outputDefault(v, strategy["default_value"]) {
			return false
		}
	}
	return true
}

func normalizeOutput(v map[string]any) bool {
	if !declaredName.MatchString(text(v["name"])) {
		return false
	}
	if v["type"] == "file" {
		if v["file"] == nil {
			v["file"] = map[string]any{}
		}
	} else if v["file"] != nil {
		return false
	}
	if v["type"] == "array" {
		if v["array_item"] == nil {
			v["array_item"] = map[string]any{"type": "object"}
		}
		item := obj(v["array_item"])
		if item["type"] == "array" || !normalizeOutputChildren(item) {
			return false
		}
	} else if v["array_item"] != nil {
		return false
	}
	return normalizeOutputChildren(v)
}

func normalizeOutputChildren(v map[string]any) bool {
	for _, raw := range entries(v["children"]) {
		if v["type"] != "object" || !normalizeOutput(obj(raw)) {
			return false
		}
	}
	return true
}

func outputDefault(v map[string]any, value any) bool {
	switch v["type"] {
	case "string":
		_, ok := value.(string)
		return ok
	case "number":
		switch value.(type) {
		case json.Number, int, int64, float64:
			return true
		}
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "object":
		return obj(value) != nil
	case "array":
		items, ok := value.([]any)
		if ok && obj(v["array_item"])["type"] == "file" {
			for _, item := range items {
				if !outputFileDefault(obj(item)) {
					return false
				}
			}
		}
		return ok
	case "file":
		return outputFileDefault(obj(value))
	}
	return false
}

func outputFileDefault(v map[string]any) bool {
	if len(v) != 2 {
		return false
	}
	switch v["transfer_method"] {
	case "remote_url":
		return text(v["url"]) != ""
	case "local_file", "tool_file", "datasource_file":
		encoded, ok := strings.CutPrefix(text(v["reference"]), "dify-file-ref:")
		if !ok {
			return false
		}
		data, err := base64.URLEncoding.DecodeString(strings.NewReplacer("+", "-", "/", "_").Replace(encoded))
		var ref map[string]any
		return err == nil && json.Unmarshal(data, &ref) == nil && text(ref["record_id"]) != ""
	}
	return false
}
