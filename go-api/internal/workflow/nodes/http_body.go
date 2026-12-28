package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"strings"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

type bodyField struct {
	Key, Type, Value string
	File             engine.Selector
}

func (c requestConfig) fields() ([]bodyField, error) {
	raw := c.Body.Data
	if len(raw) == 0 || string(raw) == "null" || string(raw) == "\"\"" {
		return nil, nil
	}
	var legacy string
	if json.Unmarshal(raw, &legacy) == nil {
		return []bodyField{{Type: "text", Value: legacy}}, nil
	}
	var data []bodyField
	if json.Unmarshal(raw, &data) != nil {
		return nil, httpError("RequestBodyError", "invalid request data")
	}
	return data, nil
}

func (c requestConfig) payload(ctx context.Context, r engine.Reader, opt HTTPOptions) ([]byte, string, string, error) {
	data, err := c.fields()
	if err != nil {
		return nil, "", "", err
	}
	switch c.Body.Type {
	case "", "none":
		if len(data) > 0 {
			return nil, "", "", httpError("RequestBodyError", "unexpected body data")
		}
		return nil, "", "", nil
	case "x-www-form-urlencoded":
		values, masked := url.Values{}, url.Values{}
		for _, field := range data {
			k, v := r.Render(field.Key), r.Render(field.Value)
			values.Set(k.Text(), v.Text())
			masked.Set(k.Log(), v.Log())
		}
		return []byte(values.Encode()), "application/x-www-form-urlencoded", masked.Encode(), nil
	case "form-data":
		return opt.form(ctx, r, data)
	case "raw-text", "json", "binary":
		if len(data) != 1 {
			return nil, "", "", httpError("RequestBodyError", "request requires one body item")
		}
	default:
		return nil, "", "", httpError("RequestBodyError", "unsupported body type")
	}
	if c.Body.Type == "binary" {
		v, ok := r.Get(data[0].File)
		if !ok || v.Kind() != engine.FileKind {
			return nil, "", "", httpError("FileFetchError", "cannot fetch file")
		}
		b, err := opt.download(ctx, v.Raw().(engine.File), opt.MaxBinarySize)
		return b, "", fmt.Sprintf("[%d bytes]", len(b)), err
	}
	group := r.Render(data[0].Value)
	if c.Body.Type == "raw-text" {
		return []byte(group.Text()), "text/plain", group.Log(), nil
	}
	raw := []byte(group.Text())
	if !json.Valid(raw) {
		raw = escapedJSON(r, data[0].Value)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return nil, "", "", httpError("RequestBodyError", "Failed to parse JSON")
	}
	return buf.Bytes(), "application/json", group.Log(), nil
}

// Retry interpolation with escaped text only inside JSON string literals.
// Objects, numbers and booleans outside strings retain their JSON types.
func escapedJSON(r engine.Reader, template string) []byte {
	var buf bytes.Buffer
	quoted, escaped := false, false
	for _, seg := range engine.ParseTemplate(template) {
		if len(seg.Selector) == 0 {
			buf.WriteString(seg.Text)
			for _, ch := range seg.Text {
				if escaped {
					escaped = false
					continue
				}
				if quoted && ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					quoted = !quoted
				}
			}
			continue
		}
		value, _ := r.Get(seg.Selector)
		if quoted {
			text, _ := json.Marshal(value.Text())
			buf.Write(text[1 : len(text)-1])
		} else {
			buf.WriteString(value.Text())
		}
	}
	return buf.Bytes()
}

func (opt HTTPOptions) download(ctx context.Context, file engine.File, limit int64) ([]byte, error) {
	if opt.Files == nil || file.Size > limit || limit < 0 {
		return nil, httpError("FileFetchError", "cannot fetch file")
	}
	b, err := opt.Files.Load(ctx, file, limit)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || int64(len(b)) > limit {
		return nil, httpError("FileFetchError", "cannot fetch file")
	}
	return b, nil
}

func (opt HTTPOptions) form(ctx context.Context, r engine.Reader, data []bodyField) ([]byte, string, string, error) {
	var b bytes.Buffer
	writer := multipart.NewWriter(&b)
	fileBytes := int64(0)
	var log strings.Builder
	hasFile := false
	for _, field := range data {
		if err := ctx.Err(); err != nil {
			return nil, "", "", err
		}
		k := r.Render(field.Key)
		if strings.ContainsAny(k.Text(), "\r\n") {
			return nil, "", "", httpError("RequestBodyError", "invalid multipart name")
		}
		if field.Type != "file" {
			value := r.Render(field.Value)
			if err := writer.WriteField(k.Text(), value.Text()); err != nil {
				return nil, "", "", err
			}
			fmt.Fprintf(&log, "%s: %s\n", k.Log(), value.Log())
			continue
		}
		v, _ := r.Get(field.File)
		var files []any
		switch v.Kind() {
		case engine.FileKind:
			files = []any{v.Raw()}
		case engine.ArrayFile:
			files = v.Raw().([]any)
		}
		for _, item := range files {
			f := item.(engine.File)
			content, err := opt.download(ctx, f, opt.MaxBinarySize-fileBytes)
			if err != nil {
				return nil, "", "", err
			}
			media := f.MIMEType
			if _, _, err := mime.ParseMediaType(media); err != nil || strings.ContainsAny(media, "\r\n") {
				media = "application/octet-stream"
			}
			header := textproto.MIMEHeader{}
			header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": k.Text(), "filename": f.Filename}))
			header.Set("Content-Type", media)
			part, err := writer.CreatePart(header)
			if err != nil {
				return nil, "", "", err
			}
			if _, err = part.Write(content); err != nil {
				return nil, "", "", err
			}
			hasFile = true
			fileBytes += int64(len(content))
			fmt.Fprintf(&log, "%s: [%d bytes]\n", k.Log(), len(content))
		}
	}
	if !hasFile {
		// Dify's multipart contract includes an empty file part for text-only forms.
		if _, err := writer.CreateFormFile("__multipart_placeholder__", ""); err != nil {
			return nil, "", "", err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", "", err
	}
	return b.Bytes(), writer.FormDataContentType(), log.String(), nil
}
