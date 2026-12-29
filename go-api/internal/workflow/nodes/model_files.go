package nodes

import (
	"context"
	"encoding/base64"
	"errors"
	"mime"
	"path"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type visionConfig struct {
	Enabled bool
	Configs struct {
		Selector engine.Selector `json:"variable_selector"`
		Detail   string
	}
}

func (v visionConfig) files(r engine.Reader) ([]engine.File, error) {
	if !v.Enabled {
		return nil, nil
	}
	path := v.Configs.Selector
	if path == nil {
		path = engine.Selector{"sys", "files"}
	}
	value, ok := r.Get(path)
	if !ok || value.Kind() == engine.Null || value.Kind() == engine.ArrayAny {
		return nil, nil
	}
	if value.Kind() != engine.FileKind && value.Kind() != engine.ArrayFile {
		return nil, &engine.NodeError{Type: "InvalidVariableTypeError", Message: "Invalid variable type for vision"}
	}
	var files []engine.File
	collectFiles(value.Raw(), &files)
	return files, nil
}

func (c *modelCall) fileParts(ctx context.Context, files []engine.File, detail string) ([]any, error) {
	media := PromptMedia{Loader: c.runtime.Files, used: c.bytes}
	parts, err := media.parts(ctx, files, detail, c.schema.supports)
	c.bytes = media.used
	return parts, err
}

// PromptMedia shares the attachment byte budget across historical and
// current messages. File metadata and contents are resolved by the host.
type PromptMedia struct {
	Loader FileLoader
	used   int64
}

func (m *PromptMedia) Content(ctx context.Context, text string, files []engine.File, detail string) (any, error) {
	parts, err := m.parts(ctx, files, detail, nil)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 {
		return text, nil
	}
	return append(parts, engine.Fields{"type": "text", "data": text}), nil
}

// Part renders one managed attachment without injecting an extra text part.
func (m *PromptMedia) Part(ctx context.Context, file engine.File, detail string) (any, error) {
	parts, err := m.parts(ctx, []engine.File{file}, detail, nil)
	if err != nil {
		return nil, err
	}
	return parts[0], nil
}

func (m *PromptMedia) parts(ctx context.Context, files []engine.File, detail string, supports func(string) bool) ([]any, error) {
	var parts []any
	if detail == "" {
		detail = "high"
	}
	if detail != "high" && detail != "low" {
		return nil, errors.New("invalid image detail")
	}
	for _, f := range files {
		feature := f.Type
		if f.Type == "image" {
			feature = "vision"
		}
		if supports != nil && (f.Type == "custom" || !supports(feature)) {
			continue
		}
		data, err := loadFile(ctx, m.Loader, f, maxModelFileBytes-m.used)
		if err != nil {
			return nil, err
		}
		m.used += int64(len(data))
		format := strings.TrimPrefix(f.Extension, ".")
		if format == "" {
			format = strings.TrimPrefix(path.Ext(f.Filename), ".")
		}
		part := engine.Fields{"type": f.Type, "format": format, "filename": f.Filename, "mime_type": f.MIMEType, "base64_data": base64.StdEncoding.EncodeToString(data), "url": ""}
		if f.Type == "image" {
			part["detail"] = detail
		}
		parts = append(parts, part)
	}
	return parts, nil
}

func (c *modelCall) addFiles(ctx context.Context, role string, files []engine.File, detail string, merge bool) error {
	if len(files) == 0 {
		return nil
	}
	parts, err := c.fileParts(ctx, files, detail)
	if err != nil || len(parts) == 0 {
		return err
	}
	last := len(c.req.Messages) - 1
	if merge && last >= 0 && c.req.Messages[last]["role"] == role {
		msg := c.req.Messages[last]
		switch content := msg["content"].(type) {
		case []any:
			msg["content"] = append(parts, content...)
		case string:
			msg["content"] = append(parts, engine.Fields{"type": "text", "data": content})
		}
		return nil
	}
	c.message(role, parts, "")
	return nil
}

func (c *modelCall) saveFile(ctx context.Context, part engine.Fields) (engine.File, error) {
	invalid := errors.New("invalid model file")
	typ, _ := part["type"].(string)
	switch typ {
	case "image", "audio", "video", "document":
	default:
		return engine.File{}, invalid
	}
	media, _ := part["mime_type"].(string)
	if base, _, err := mime.ParseMediaType(media); err == nil {
		media = base
	} else {
		return engine.File{}, invalid
	}
	if c.runtime.Files == nil {
		return engine.File{}, errors.New("model file storage unavailable")
	}
	b64, _ := part["base64_data"].(string)
	url, _ := part["url"].(string)
	name, _ := part["filename"].(string)
	name = path.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == ".." || name == "/" || strings.ContainsAny(name, "\r\n\x00") {
		name = "model"
		if format, ok := part["format"].(string); ok && len(format) <= 12 && !strings.ContainsAny(format, "/\\.\r\n\x00") && format != "" {
			name += "." + format
		}
	}
	limit := int64(maxModelFileBytes) - c.bytes
	var data []byte
	var err error
	switch {
	case b64 != "":
		if int64(len(b64)) > int64(base64.StdEncoding.EncodedLen(int(limit))) {
			return engine.File{}, invalid
		}
		data, err = base64.StdEncoding.DecodeString(b64)
	case url != "":
		file := engine.File{Type: typ, TransferMethod: "remote_url", RemoteURL: url, MIMEType: media, Filename: name}
		if _, err := engine.NewValue(file); err != nil {
			return engine.File{}, invalid
		}
		data, err = loadFile(ctx, c.runtime.Files, file, limit)
	default:
		return engine.File{}, invalid
	}
	if err != nil || int64(len(data)) > limit {
		return engine.File{}, invalid
	}
	c.bytes += int64(len(data))
	saved, err := c.runtime.Files.Store(ctx, name, media, data)
	if err != nil {
		return engine.File{}, &engine.NodeError{Type: "FileSaveError", Message: "Cannot save model file", Uncertain: true}
	}
	return saved, nil
}
