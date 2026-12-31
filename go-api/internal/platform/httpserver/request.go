package httpserver

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
)

// DecodeJSON accepts a single bounded JSON document, preserving exact numbers
// in dynamic request fields. Body parsing happens only after admission.
func DecodeJSON(w http.ResponseWriter, r *http.Request, dest any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.UseNumber()
	if err := dec.Decode(dest); err != nil || dec.Decode(new(any)) != io.EOF {
		WriteError(w, 400, "bad_request", "Invalid JSON payload.")
		return false
	}
	return true
}

// MissingFields follows Dify's Pydantic error string, including field ordering.
func MissingFields(w http.ResponseWriter, fields ...string) {
	problems := make([]InvalidInput, len(fields))
	for i, key := range fields {
		problems[i] = InvalidInput{"missing", []any{key}, "Field required"}
	}
	writeModelErrors(w, problems...)
}

// ReadModel follows the Console model_validate decorator. Only JSON bodies
// are read. Empty or malformed JSON becomes an object with missing fields.
func ReadModel(w http.ResponseWriter, r *http.Request, model string, limit int64) (*OpenBody, bool) {
	if r.Method == http.MethodGet || r.Method == http.MethodDelete && len(r.URL.Query()) != 0 {
		return OpenQuery(r), true
	}
	media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if media != "application/json" && (!strings.HasPrefix(media, "application/") || !strings.HasSuffix(media, "+json")) {
		return &OpenBody{}, true
	}
	return readJSONObject(w, r, model, limit, writeModelErrors)
}

func (b *OpenBody) ValidModel(w http.ResponseWriter) bool {
	if len(b.problems) == 0 {
		return true
	}
	writeModelErrors(w, b.problems...)
	return false
}

func writeModelErrors(w http.ResponseWriter, problems ...InvalidInput) {
	issues := make([]string, len(problems))
	for i, problem := range problems {
		path := make([]string, len(problem.Loc))
		for j, key := range problem.Loc {
			part, _ := json.Marshal(key)
			path[j] = string(part)
		}
		kind, _ := json.Marshal(problem.Type)
		message, _ := json.Marshal(problem.Message)
		issues[i] = fmt.Sprintf(`{"type": %s, "loc": [%s], "msg": %s}`, kind, strings.Join(path, ", "), message)
	}
	WriteError(w, 422, "unprocessable_entity", "["+strings.Join(issues, ", ")+"]")
}

// StrictObject validates a nested object in a model that forbids extra
// fields. Preserve array indices and discriminators in every issue path.
func (b *OpenBody) StrictObject(path []any, fields map[string]any, validate func(*OpenBody)) {
	child := &OpenBody{fields: fields}
	validate(child)
	child.rejectExtras()
	for _, issue := range child.problems {
		loc := append(path[:len(path):len(path)], issue.Loc...)
		b.RejectAt(loc, issue.Type, issue.Message)
	}
}

func (b *OpenBody) ValidStrictModel(w http.ResponseWriter) bool {
	b.rejectExtras()
	return b.ValidModel(w)
}
