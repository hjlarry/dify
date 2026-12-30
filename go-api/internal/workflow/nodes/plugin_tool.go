package nodes

import (
	"context"
	"maps"
	"net/url"
	"path"
	"strings"

	"github.com/google/uuid"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

// InvokePlugin passes through typed tool messages. A plugin receives the
// stream itself, unlike a tool node which aggregates text and variables.
func (rt ToolRuntime) InvokePlugin(ctx context.Context, spec ToolSpec, args engine.Fields, emit func(provider.ToolMessage) error) error {
	if emit == nil || rt.Resolve == nil || args == nil {
		return provider.ErrInvalid
	}
	binding, err := rt.Resolve(ctx, spec)
	if err != nil {
		return err
	}
	if binding.Invoke == nil {
		return provider.ErrMissing
	}
	values := maps.Clone(args)
	for key, rule := range binding.Parameters {
		value, exists := args[key]
		if !exists {
			value = rule.Default
		}
		if value == nil {
			if rule.Required {
				return provider.ErrInvalid
			}
			continue
		}
		v, err := rt.toolArgument(ctx, rule, value)
		if err != nil {
			return provider.ErrInvalid
		}
		values[key] = v
	}
	stream := newToolStream(ctx, "", rt, nil)
	_, err = binding.Invoke(ctx, values, func(m provider.ToolMessage) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := stream.pluginFiles(&m); err != nil {
			return err
		}
		return emit(m)
	})
	return err
}

func (s *toolStream) pluginFiles(m *provider.ToolMessage) error {
	switch m.Type {
	case "image_link", "binary_link":
		m.Meta = maps.Clone(m.Meta)
		if m.Meta == nil {
			m.Meta = engine.Fields{}
		}
		id := linkedToolFile(m.Message)
		if existing, _ := m.Meta["tool_file_id"].(string); existing != "" {
			if id != "" && id != existing {
				return provider.ErrInvalid
			}
			id = existing
		}
		if id != "" {
			if s.rt.ResolveFile == nil {
				return provider.ErrInvalid
			}
			f, err := s.rt.ResolveFile(s.ctx, engine.Fields{"transfer_method": "tool_file", "tool_file_id": id})
			if err != nil || f.RelatedID() != id {
				return provider.ErrInvalid
			}
			m.Meta["tool_file_id"] = id
		}
	case "image", "blob", "file":
		before := len(s.files)
		if err := s.accept(*m); err != nil {
			return err
		}
		if len(s.files) != before+1 {
			return provider.ErrProtocol
		}
		f := s.files[before]
		if f.TransferMethod != "tool_file" {
			return provider.ErrProtocol
		}
		meta := maps.Clone(m.Meta)
		if meta == nil {
			meta = engine.Fields{}
		}
		delete(meta, "file")
		meta["tool_file_id"] = f.RelatedID()
		kind := "binary_link"
		if m.Type == "image" || f.Type == "image" {
			kind = "image_link"
		} else if m.Type == "file" {
			kind = "link"
			if meta["mime_type"] == nil {
				meta["mime_type"] = f.MIMEType
			}
		}
		ext := f.Extension
		if ext == "" {
			ext = ".bin"
		}
		*m = provider.ToolMessage{Type: kind, Message: engine.Fields{"text": "/files/tools/" + f.RelatedID() + ext}, Meta: meta}
	case "blob_chunk":
		return provider.ErrProtocol
	}
	return nil
}

func linkedToolFile(message engine.Fields) string {
	text, _ := message["text"].(string)
	u, err := url.Parse(text)
	if err != nil || !strings.HasPrefix(u.Path, "/files/tools/") {
		return ""
	}
	name := strings.TrimPrefix(u.Path, "/files/tools/")
	id := strings.TrimSuffix(name, path.Ext(name))
	if uuid.Validate(id) != nil {
		return ""
	}
	return id
}
