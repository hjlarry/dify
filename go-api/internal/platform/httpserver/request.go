package httpserver

import (
	"encoding/json"
	"fmt"
	"io"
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
	issues := make([]string, 0, len(fields))
	for _, key := range fields {
		issues = append(issues, fmt.Sprintf(`{"type": "missing", "loc": [%q], "msg": "Field required"}`, key))
	}
	WriteError(w, 422, "unprocessable_entity", "["+strings.Join(issues, ", ")+"]")
}
