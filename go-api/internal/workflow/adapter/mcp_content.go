package adapter

import (
	"encoding/base64"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func emitMCP(reply engine.Fields, structured bool, emit func(provider.ToolMessage) error) error {
	content, ok := reply["content"].([]any)
	if !ok {
		return provider.ErrProtocol
	}
	for _, raw := range content {
		v, ok := raw.(engine.Fields)
		if !ok {
			return provider.ErrProtocol
		}
		var err error
		switch v["type"] {
		case "text":
			value, ok := v["text"].(string)
			if !ok {
				return provider.ErrProtocol
			}
			err = emitMCPText(value, emit)
		case "image", "audio":
			err = emitMCPBlob(v["data"], v["mimeType"], emit)
		case "resource":
			resource, _ := v["resource"].(engine.Fields)
			if text, ok := resource["text"].(string); ok {
				err = emit(provider.ToolMessage{Type: "text", Message: engine.Fields{"text": text}})
			} else {
				err = emitMCPBlob(resource["blob"], resource["mimeType"], emit)
			}
		}
		if err != nil {
			return err
		}
	}
	extra, _ := reply["structuredContent"].(engine.Fields)
	if len(extra) == 0 {
		return nil
	}
	if !structured {
		return emit(provider.ToolMessage{Type: "json", Message: engine.Fields{"json_object": extra}})
	}
	for _, k := range slices.Sorted(maps.Keys(extra)) {
		if err := emit(provider.ToolMessage{Type: "variable", Message: engine.Fields{"variable_name": k, "variable_value": extra[k], "stream": false}}); err != nil {
			return err
		}
	}
	return nil
}

func emitMCPBlob(raw, media any, emit func(provider.ToolMessage) error) error {
	encoded, ok := raw.(string)
	if !ok {
		return provider.ErrProtocol
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return provider.ErrProtocol
	}
	mime, _ := media.(string)
	if mime == "" {
		mime = "application/octet-stream"
	}
	return emit(provider.ToolMessage{Type: "blob", Message: engine.Fields{"blob": data}, Meta: engine.Fields{"mime_type": mime}})
}

func emitMCPText(text string, emit func(provider.ToolMessage) error) error {
	obj := func(value any) error {
		return emit(provider.ToolMessage{Type: "json", Message: engine.Fields{"json_object": value}})
	}
	s := strings.TrimSpace(text)
	if (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) && json.Valid([]byte(s)) {
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		var value any
		if err := d.Decode(&value); err != nil {
			return provider.ErrProtocol
		}
		switch v := value.(type) {
		case engine.Fields:
			return obj(v)
		case []any:
			if !slices.ContainsFunc(v, func(item any) bool { _, ok := item.(engine.Fields); return !ok }) {
				for _, item := range v {
					if err := obj(item); err != nil {
						return err
					}
				}
				return nil
			}
			val, err := engine.NewValue(v)
			if err != nil {
				return provider.ErrProtocol
			}
			text = val.Diagnostic()
		}
	}
	return emit(provider.ToolMessage{Type: "text", Message: engine.Fields{"text": text}})
}
