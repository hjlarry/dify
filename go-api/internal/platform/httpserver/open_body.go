package httpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

// OpenBody consumes a strict OpenAPI object field by field. Report all
// validation errors in model order, then reject unconsumed keys.
type OpenBody struct {
	fields   map[string]any
	problems []InvalidInput
}

func ReadOpenBody(w http.ResponseWriter, r *http.Request, model string, limit int64, fileFields ...string) (*OpenBody, bool) {
	if media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); media == "multipart/form-data" {
		return readOpenMultipart(w, r, limit, fileFields)
	}
	return readJSONObject(w, r, model, limit, ValidationFailed)
}

func readJSONObject(w http.ResponseWriter, r *http.Request, model string, limit int64, reject func(http.ResponseWriter, ...InvalidInput)) (*OpenBody, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.UseNumber()
	var value any
	err := dec.Decode(&value)
	if err == nil {
		if trailing := dec.Decode(new(any)); trailing != io.EOF {
			err = trailing
			value = nil
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		WriteError(w, 413, "request_entity_too_large", "Request body too large.")
		return nil, false
	}
	// The original OpenAPI JSON reader treats empty or invalid JSON as
	// an empty object, so missing required fields still get a 422.
	if err != nil {
		value = nil
	}
	switch v := value.(type) {
	case map[string]any:
		return &OpenBody{fields: v}, true
	case []any:
		if len(v) == 0 {
			return &OpenBody{}, true
		}
	case nil:
		return &OpenBody{}, true
	case string:
		if v == "" {
			return &OpenBody{}, true
		}
	case bool:
		if !v {
			return &OpenBody{}, true
		}
	case json.Number:
		if n, err := v.Float64(); err == nil && n == 0 {
			return &OpenBody{}, true
		}
	}
	reject(w, InvalidInput{"model_type", []any{}, "Input should be a valid dictionary or instance of " + model})
	return nil, false
}

func (b *OpenBody) Reject(name, kind, message string) {
	b.RejectAt([]any{name}, kind, message)
}

func (b *OpenBody) RejectAt(path []any, kind, message string) {
	b.problems = append(b.problems, InvalidInput{Type: kind, Loc: path, Message: message})
}

func (b *OpenBody) Take(name string, required bool) (any, bool) {
	v, ok := b.fields[name]
	delete(b.fields, name)
	if !ok && required {
		b.Reject(name, "missing", "Field required")
	}
	return v, ok
}

// BoolDefault accepts a missing key but rejects an explicit null.
func (b *OpenBody) BoolDefault(name string, fallback bool) bool {
	if _, present := b.fields[name]; present {
		if value := b.Bool(name, true); value != nil {
			return *value
		}
	}
	return fallback
}

func (b *OpenBody) Bool(name string, required bool) *bool {
	raw, ok := b.Take(name, required)
	if !ok || raw == nil && !required {
		return nil
	}
	if v, ok := InputBool(raw); ok {
		return &v
	}
	switch raw.(type) {
	case string, json.Number:
		b.Reject(name, "bool_parsing", "Input should be a valid boolean, unable to interpret input")
	default:
		b.Reject(name, "bool_type", "Input should be a valid boolean")
	}
	return nil
}

// InputBool accepts Pydantic's boolean spellings in JSON request fields.
func InputBool(raw any) (bool, bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		switch strings.ToLower(v) {
		case "1", "on", "t", "true", "y", "yes":
			return true, true
		case "0", "off", "f", "false", "n", "no":
			return false, true
		}
	case json.Number:
		if n, err := v.Float64(); err == nil && (n == 1 || n == 0) {
			return n == 1, true
		}
	}
	return false, false
}

func (b *OpenBody) rejectExtras() {
	for _, name := range slices.Sorted(maps.Keys(b.fields)) {
		b.Reject(name, "extra_forbidden", "Extra inputs are not permitted")
	}
}

func (b *OpenBody) Valid(w http.ResponseWriter) bool {
	b.rejectExtras()
	return b.ValidFields(w)
}

// ValidFields checks a model that ignores undeclared fields.
func (b *OpenBody) ValidFields(w http.ResponseWriter) bool {
	if len(b.problems) == 0 {
		return true
	}
	ValidationFailed(w, b.problems...)
	return false
}

// StringDefault accepts an omitted field, but a present value must be a string.
func (b *OpenBody) StringDefault(name, fallback string, max int) string {
	if _, present := b.fields[name]; present {
		if value := b.String(name, true, max); value != nil {
			return *value
		}
	}
	return fallback
}

func (b *OpenBody) String(name string, required bool, max int) *string {
	raw, ok := b.Take(name, required)
	if !ok || raw == nil && !required {
		return nil
	}
	s, ok := raw.(string)
	if !ok {
		b.Reject(name, "string_type", "Input should be a valid string")
		return nil
	}
	if max > 0 && utf8.RuneCountInString(s) > max {
		b.Reject(name, "string_too_long", fmt.Sprintf("String should have at most %d characters", max))
	}
	return &s
}

func OpenModeMismatch(w http.ResponseWriter) {
	WriteJSON(w, 422, map[string]any{"code": "app_mode_mismatch", "status": 422,
		"message": "This op does not serve apps of this mode.", "hint": "describe.console_app shows the app's mode."})
}

// OpenQuery takes the first value of each key, like the OpenAPI request
// adapter. Call ValidFields for models that ignore extra query parameters.
func OpenQuery(r *http.Request) *OpenBody {
	fields := map[string]any{}
	for key, values := range r.URL.Query() {
		if len(values) > 0 {
			fields[key] = values[0]
		}
	}
	return &OpenBody{fields: fields}
}

// QueryInt decodes an optional bounded integer without discarding validation
// errors on the other fields in the query.
func (b *OpenBody) QueryInt(name string, fallback, low, high int) int {
	value := b.String(name, false, 0)
	if value == nil {
		return fallback
	}
	n, err := OpenInteger(*value)
	switch {
	case err != nil:
		b.Reject(name, "int_parsing", "Input should be a valid integer, unable to parse string as an integer")
	case n < low:
		b.Reject(name, "greater_than_equal", fmt.Sprintf("Input should be greater than or equal to %d", low))
	case n > high:
		b.Reject(name, "less_than_equal", fmt.Sprintf("Input should be less than or equal to %d", high))
	default:
		return n
	}
	return fallback
}
