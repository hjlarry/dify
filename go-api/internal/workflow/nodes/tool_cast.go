package nodes

import (
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (p ToolParameter) cast(raw any) (any, error) {
	if raw == nil {
		return nil, nil
	}
	if p.Multiple {
		if list, ok := raw.([]any); ok {
			return list, nil
		}
		return []any{raw}, nil
	}
	switch p.Type {
	case "string", "select", "secret-input", "checkbox", "dynamic-select":
		if str, ok := raw.(string); ok {
			return str, nil
		}
		v, err := engine.NewValue(raw)
		if err != nil {
			return nil, err
		}
		return v.Diagnostic(), nil
	case "number", "integer":
		if n, ok := raw.(int); ok {
			return int64(n), nil
		}
		n, ok := converted(engine.Number, raw, false)
		if ok {
			return n, nil
		}
	case "boolean":
		if s, ok := raw.(string); ok {
			switch strings.ToLower(s) {
			case "false", "no", "n", "0":
				return false, nil
			}
		}
		v, err := engine.NewValue(raw)
		if err != nil {
			return nil, err
		}
		return !empty(v.Raw()), nil
	case "file", "files", "system_files":
		var files []any
		switch value := raw.(type) {
		case []any:
			files = value
		case engine.File:
			files = []any{value}
		default:
			return nil, engine.ErrType
		}
		for _, item := range files {
			if _, ok := item.(engine.File); !ok {
				return nil, engine.ErrType
			}
		}
		if p.Type == "file" {
			if len(files) != 1 {
				return nil, engine.ErrType
			}
			return files[0], nil
		}
		return files, nil
	case "array", "object", "tools-selector", "app-selector", "model-selector":
		if s, ok := raw.(string); ok {
			data, err := toolJSON(s)
			if err != nil {
				return nil, err
			}
			raw = data
		}
		if p.Type == "array" || p.Type == "tools-selector" {
			if list, ok := raw.([]any); ok {
				return list, nil
			}
		} else if obj, ok := raw.(engine.Fields); ok {
			return obj, nil
		}
	case "date":
		if raw == "" {
			return "", nil
		}
		if str, ok := raw.(string); ok {
			if _, err := time.Parse(time.DateOnly, str); err == nil {
				return str, nil
			}
		}
	case "date-range":
		dates := engine.Fields{}
		if raw == "" {
			return dates, nil
		}
		if s, ok := raw.(string); ok {
			if strings.HasPrefix(strings.TrimSpace(s), "{") {
				v, err := toolJSON(s)
				if err != nil {
					return nil, err
				}
				raw = v
			} else {
				raw = engine.Fields{"start": s}
			}
		}
		if obj, ok := raw.(engine.Fields); ok {
			for _, k := range []string{"start", "end"} {
				if obj[k] == nil || obj[k] == "" {
					continue
				}
				v, err := (ToolParameter{Type: "date"}).cast(obj[k])
				if err != nil {
					return nil, err
				}
				dates[k] = v
			}
			if dates["start"] != nil && dates["end"] != nil && dates["start"].(string) > dates["end"].(string) {
				return nil, engine.ErrType
			}
			return dates, nil
		}
	default:
		return raw, nil
	}
	return nil, engine.ErrType
}
