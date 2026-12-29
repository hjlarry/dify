package httpserver

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
)

// ReadOpenFolder streams a map of paths to file parts. A folder can exceed
// ParseMultipartForm's fixed 1,000-part cap. Apply the operation's own body
// and part limits without changing the process-wide multipart settings.
func ReadOpenFolder(w http.ResponseWriter, r *http.Request, model, field string, limit int64, parts int) (*OpenBody, bool) {
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media != "multipart/form-data" {
		return ReadOpenBody(w, r, model, limit, field)
	}
	invalid := func(msg string) (*OpenBody, bool) { WriteError(w, 422, "invalid_param", msg); return nil, false }
	failed := func(err error) (*OpenBody, bool) {
		var large *http.MaxBytesError
		if errors.As(err, &large) || errors.Is(err, multipart.ErrMessageTooLarge) {
			WriteError(w, 413, "request_entity_too_large", "Request body too large.")
			return nil, false
		}
		return invalid("A request part could not be used")
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	reader, err := r.MultipartReader()
	if err != nil {
		return failed(err)
	}
	body := map[string]any{}
	files := map[string]any{}
	for i := 0; ; i++ {
		p, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return failed(err)
		}
		if i >= parts {
			return failed(multipart.ErrMessageTooLarge)
		}
		key := p.FormName()
		raw, err := io.ReadAll(p)
		if err != nil {
			return failed(err)
		}
		if p.FileName() == "" {
			if key == field {
				return invalid(key + ": takes file parts, not JSON text")
			}
			if _, seen := body[key]; seen {
				continue
			}
			value, ok := openTextPart(bytes.NewReader(raw))
			if !ok {
				return invalid(key + ": part must be JSON text")
			}
			body[key] = value
			continue
		}
		m := openPartName.FindStringSubmatch(key)
		if m == nil {
			return invalid(key + ": file parts are named field, field[], field[key] or field[key][]")
		}
		if m[1] != field {
			return invalid(key + ": " + m[1] + " does not take a file")
		}
		if m[2] == "" {
			ValidationFailed(w, InvalidInput{Type: "dict_type", Loc: []any{field}, Message: "Input should be a valid dictionary"})
			return nil, false
		}
		if m[3] != "" {
			return invalid(m[2] + ": given more than once")
		}
		if _, seen := files[m[2]]; seen {
			return invalid(key + ": one part expected; name it " + key + "[] for a list")
		}
		files[m[2]] = raw
	}
	if len(files) > 0 {
		body[field] = files
	}
	return &OpenBody{fields: body}, true
}
