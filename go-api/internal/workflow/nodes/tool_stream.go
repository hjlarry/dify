package nodes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const maxToolBytes = 32 << 20

// Tool messages retain their own order. Streamed named variables have a
// separate final marker and are never concatenated into the text reply.
type toolStream struct {
	ctx     context.Context
	id      string
	rt      ToolRuntime
	emit    engine.Emit
	text    strings.Builder
	files   []engine.File
	json    []any
	vars    engine.Fields
	order   []string
	streams map[string]*strings.Builder
	bytes   int
}

func newToolStream(ctx context.Context, id string, rt ToolRuntime, emit engine.Emit) *toolStream {
	return &toolStream{ctx: ctx, id: id, rt: rt, emit: emit, vars: engine.Fields{}, streams: map[string]*strings.Builder{}}
}

func (s *toolStream) send(key, text string, final bool) error {
	if s.emit == nil {
		return nil
	}
	return s.emit(engine.Chunk{Selector: engine.Selector{s.id, key}, Text: text, Final: final})
}

func (s *toolStream) accept(m provider.ToolMessage) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	b, err := json.Marshal(m)
	if err != nil || len(b) > maxToolBytes-s.bytes {
		return toolError("ToolNodeError", "Invalid or excessive tool response")
	}
	s.bytes += len(b)
	switch m.Type {
	case "text", "link":
		text, ok := m.Message["text"].(string)
		if !ok {
			return provider.ErrProtocol
		}
		if m.Type == "link" {
			if m.Meta["file"] != nil {
				if err := s.link(m); err != nil {
					return err
				}
				text = "File: " + text + "\n"
			} else {
				text = "Link: " + text + "\n"
			}
		}
		s.text.WriteString(text)
		return s.send("text", text, false)
	case "json":
		raw := m.Message["json_object"]
		switch raw.(type) {
		case engine.Fields, []any:
			if !empty(raw) {
				s.json = append(s.json, raw)
			}
		default:
			return provider.ErrProtocol
		}
	case "variable":
		key, _ := m.Message["variable_name"].(string)
		val, provided := m.Message["variable_value"]
		if key == "" || !provided {
			return provider.ErrProtocol
		}
		if _, ok := s.vars[key]; !ok {
			s.order = append(s.order, key)
		}
		if m.Message["stream"] != true {
			s.vars[key] = val
			if b := s.streams[key]; b != nil {
				str, ok := val.(string)
				if !ok {
					return provider.ErrProtocol
				}
				b.Reset()
				b.WriteString(str)
			}
			return nil
		}
		str, ok := val.(string)
		if !ok {
			return toolError("ToolNodeError", "When 'stream' is True, 'variable_value' must be a string.")
		}
		b := s.streams[key]
		if b == nil {
			b = &strings.Builder{}
			if current, ok := s.vars[key]; ok {
				prefix, ok := current.(string)
				if !ok {
					return provider.ErrProtocol
				}
				b.WriteString(prefix)
			}
			s.streams[key] = b
			s.vars[key] = ""
		}
		b.WriteString(str)
		return s.send(key, str, false)
	case "image", "image_link", "binary_link", "file":
		return s.link(m)
	case "blob":
		if id, _ := m.Meta["tool_file_id"].(string); id != "" {
			return s.link(m)
		}
		return s.blob(m)
	case "blob_chunk":
		// The daemon adapter must have assembled complete bounded blobs.
		return provider.ErrProtocol
	}
	return nil
}

func (s *toolStream) link(m provider.ToolMessage) error {
	var file engine.File
	var err error
	if data, exists := m.Meta["file"].(engine.Fields); exists && s.rt.ResolveFile != nil {
		file, err = s.rt.ResolveFile(s.ctx, data)
	} else if id, _ := m.Meta["tool_file_id"].(string); id != "" && s.rt.ResolveFile != nil {
		file, err = s.rt.ResolveFile(s.ctx, engine.Fields{"tool_file_id": id, "transfer_method": "tool_file"})
	} else if m.Type == "image" || m.Type == "image_link" || m.Type == "binary_link" {
		url, _ := m.Message["text"].(string)
		media, _ := m.Meta["mime_type"].(string)
		kind := "image"
		if m.Type == "binary_link" {
			kind = "custom"
		}
		remote := engine.File{Type: kind, TransferMethod: "remote_url", RemoteURL: url, MIMEType: media}
		if _, err := engine.NewValue(remote); err != nil {
			return provider.ErrProtocol
		}
		data, err := loadFile(s.ctx, s.rt.Files, remote, int64(maxToolBytes-s.bytes))
		if err != nil {
			return err
		}
		s.bytes += len(data)
		return s.blob(provider.ToolMessage{Message: engine.Fields{"blob": data}, Meta: m.Meta})
	} else {
		return toolError("ToolFileError", "Tool file reference is unavailable")
	}
	if err != nil {
		return toolError("ToolFileError", "Failed to resolve tool file")
	}
	if _, err := engine.NewValue(file); err != nil {
		return provider.ErrProtocol
	}
	s.files = append(s.files, file)
	return nil
}

func (s *toolStream) blob(m provider.ToolMessage) error {
	if s.rt.Files == nil {
		return toolError("ToolFileError", "Tool file storage is unavailable")
	}
	var data []byte
	switch raw := m.Message["blob"].(type) {
	case []byte:
		data = raw
	case string:
		var err error
		data, err = base64.StdEncoding.DecodeString(raw)
		if err != nil {
			return provider.ErrProtocol
		}
	default:
		return provider.ErrProtocol
	}
	media, _ := m.Meta["mime_type"].(string)
	if media == "" {
		media, _ = m.Meta["mimetype"].(string)
	}
	if media == "" {
		media = "application/octet-stream"
	}
	name, _ := m.Meta["filename"].(string)
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "/" || name == "." || name == ".." || strings.ContainsAny(name, "\r\n\x00") {
		name = "tool-file"
	}
	file, err := s.rt.Files.Store(s.ctx, name, media, data)
	if err != nil {
		return &engine.NodeError{Type: "ToolFileError", Message: "Failed to save tool file", Uncertain: true}
	}
	s.files = append(s.files, file)
	return nil
}

func (s *toolStream) finish(out engine.Result) (engine.Result, error) {
	if err := s.ctx.Err(); err != nil {
		return out, err
	}
	attachments, err := engine.Typed(engine.ArrayFile, s.files)
	if err != nil {
		return out, err
	}
	if len(s.json) == 0 {
		s.json = []any{engine.Fields{"data": []any{}}}
	}
	values := engine.Fields{"text": s.text.String(), "files": attachments, "json": s.json}
	order := []string{"text", "files", "json"}
	for _, key := range s.order {
		if b := s.streams[key]; b != nil {
			s.vars[key] = b.String()
		}
		if _, err := engine.NewValue(s.vars[key]); err != nil {
			return out, errors.New("invalid tool variable")
		}
		if _, exists := values[key]; !exists {
			order = append(order, key)
		}
		values[key] = s.vars[key]
	}
	if err := s.send("text", "", true); err != nil {
		return out, err
	}
	for _, key := range s.order {
		if s.streams[key] != nil {
			if err := s.send(key, "", true); err != nil {
				return out, err
			}
		}
	}
	out.Outputs, out.Order = values, order
	return out, nil
}
