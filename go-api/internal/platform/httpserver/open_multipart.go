package httpserver

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

var openPartName = regexp.MustCompile(`^([^\[\]]+)(?:\[([^\[\]]+)\])?(\[\])?$`)

func openTextPart(r io.Reader) (any, bool) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	var value any
	if dec.Decode(&value) != nil || dec.Decode(new(any)) != io.EOF {
		return nil, false
	}
	return value, true
}

// Multipart has the same shape as a JSON model. Each text part carries one
// JSON value. Only declared file fields may contain uploaded file headers.
// The HTTP server removes any spooled files when the handler returns.
func readOpenMultipart(w http.ResponseWriter, r *http.Request, limit int64, fileFields []string) (*OpenBody, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseMultipartForm(min(limit, 4<<20)); err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) || errors.Is(err, multipart.ErrMessageTooLarge) {
			WriteError(w, 413, "request_entity_too_large", "Request body too large.")
		} else {
			WriteError(w, 422, "invalid_param", "A request part could not be used")
		}
		return nil, false
	}
	invalid := func(msg string) (*OpenBody, bool) { WriteError(w, 422, "invalid_param", msg); return nil, false }
	body := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(r.MultipartForm.Value)) {
		if slices.Contains(fileFields, name) {
			return invalid(name + ": takes file parts, not JSON text")
		}
		v, ok := openTextPart(strings.NewReader(r.MultipartForm.Value[name][0]))
		if !ok {
			return invalid(name + ": part must be JSON text")
		}
		body[name] = v
	}
	for _, name := range slices.Sorted(maps.Keys(r.MultipartForm.File)) {
		m := openPartName.FindStringSubmatch(name)
		if m == nil {
			return invalid(name + ": file parts are named field, field[], field[key] or field[key][]")
		}
		field, key, many := m[1], m[2], m[3] != ""
		if !slices.Contains(fileFields, field) {
			return invalid(name + ": " + field + " does not take a file")
		}
		parts := r.MultipartForm.File[name]
		if !many && len(parts) != 1 {
			return invalid(name + ": one part expected; name it " + name + "[] for a list")
		}
		target, leaf := body, field
		if key != "" {
			if _, ok := body[field]; !ok {
				body[field] = map[string]any{}
			}
			target, _ = body[field].(map[string]any)
			leaf = key
		}
		if _, exists := target[leaf]; target == nil || exists {
			return invalid(name + ": given more than once")
		}
		if many {
			list := make([]any, len(parts))
			for i, p := range parts {
				list[i] = p
			}
			target[leaf] = list
		} else {
			target[leaf] = parts[0]
		}
	}
	return &OpenBody{fields: body}, true
}
