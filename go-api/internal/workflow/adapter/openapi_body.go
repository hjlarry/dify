package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"math"
	"mime"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"slices"
	"strconv"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func (c apiCall) body(ctx context.Context, args engine.Fields) ([]byte, string, error) {
	media, schema, err := c.bodySchema()
	if err != nil || media == "" {
		return nil, "", err
	}
	fields := engine.Fields{}
	for _, name := range slices.Sorted(maps.Keys(schema.Properties)) {
		rule := schema.Properties[name]
		value, ok := args[name]
		if !ok {
			if slices.Contains(schema.Required, name) {
				return nil, "", missingArgument(name)
			}
			if def, exists := rule["default"]; exists {
				fields[name] = def
			}
			continue
		}
		item, _ := rule["items"].(engine.Fields)
		if rule["format"] == "binary" || item["format"] == "binary" {
			if media != "multipart/form-data" {
				return nil, "", provider.ErrInvalid
			}
			fields[name] = value
			continue
		}
		fields[name], _ = bodyProperty(rule, value, 0)
	}
	switch media {
	case "application/json":
		raw, err := json.Marshal(fields)
		return raw, media, err
	case "application/x-www-form-urlencoded":
		form := url.Values{}
		for k, v := range fields {
			addFormValue(form, k, v)
		}
		return []byte(form.Encode()), media, nil
	case "multipart/form-data":
		return c.multipart(ctx, fields)
	default:
		return nil, "", provider.ErrInvalid
	}
}

func bodyProperty(rule engine.Fields, value any, depth int) (any, bool) {
	if depth > 12 {
		return value, false
	}
	if choices, ok := rule["anyOf"].([]any); ok {
		for _, choice := range choices {
			part, _ := choice.(engine.Fields)
			if v, ok := bodyProperty(part, value, depth+1); ok {
				return v, true
			}
		}
		return value, false
	}
	raw := apiString(value)
	switch rule["type"] {
	case "string":
		return raw, true
	case "int", "integer", "number":
		if rule["type"] == "number" && strings.ContainsAny(raw, ".eE") {
			n, err := strconv.ParseFloat(raw, 64)
			if err == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
				return n, true
			}
		} else if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			return n, true
		}
	case "boolean":
		switch strings.ToLower(raw) {
		case "true", "1":
			return true, true
		case "false", "0":
			return false, true
		}
		if depth == 0 {
			return raw != "" && value != nil, true
		}
	case "null":
		if value == nil || value == "" {
			return nil, true
		}
	case "array", "object":
		if _, ok := value.(string); !ok {
			return value, true
		}
		if json.Valid([]byte(raw)) {
			d := json.NewDecoder(strings.NewReader(raw))
			d.UseNumber()
			var v any
			if d.Decode(&v) == nil {
				return v, true
			}
		}
	}
	return value, false
}

func (c apiCall) multipart(ctx context.Context, fields engine.Fields) ([]byte, string, error) {
	const limit = 32 << 20
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if strings.ContainsAny(key, "\r\n\x00") {
			return nil, "", provider.ErrInvalid
		}
		items, ok := fields[key].([]any)
		if !ok {
			items = []any{fields[key]}
		}
		for _, item := range items {
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			if f, ok := item.(engine.File); ok {
				if c.files == nil || strings.ContainsAny(f.Filename+f.MIMEType, "\r\n\x00") {
					return nil, "", provider.ErrInvalid
				}
				contentType := f.MIMEType
				if contentType == "" {
					contentType = "application/octet-stream"
				}
				h := textproto.MIMEHeader{}
				h.Set("Content-Type", contentType)
				h.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": key, "filename": f.Filename}))
				w, err := writer.CreatePart(h)
				if err != nil {
					return nil, "", provider.ErrInvalid
				}
				remaining := int64(limit - body.Len())
				if remaining < 0 || f.Size > remaining {
					return nil, "", provider.ErrInvalid
				}
				b, err := c.files.Load(ctx, f, remaining)
				if err != nil || int64(len(b)) > remaining {
					return nil, "", provider.ErrInvalid
				}
				if _, err := w.Write(b); err != nil {
					return nil, "", err
				}
			} else {
				if err := writer.WriteField(key, apiString(item)); err != nil {
					return nil, "", err
				}
			}
			if body.Len() > limit {
				return nil, "", provider.ErrInvalid
			}
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}
