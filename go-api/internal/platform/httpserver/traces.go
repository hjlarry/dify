package httpserver

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/platform/errtext"
)

var validTrace = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var traceparent = regexp.MustCompile(`^[0-9a-f]{2}-([0-9a-f]{32})-[0-9a-f]{16}-[0-9a-f]{2}$`)

func TraceIDs(r *http.Request, bodyTrace any, bodySession json.RawMessage) (string, string, error) {
	q := r.URL.Query()
	trace := r.Header.Get("X-Trace-Id")
	if trace == "" {
		trace = q.Get("trace_id")
	}
	if trace == "" {
		trace, _ = bodyTrace.(string)
	}
	if trace == "" {
		if m := traceparent.FindStringSubmatch(r.Header.Get("traceparent")); m != nil && m[1] != strings.Repeat("0", 32) {
			trace = m[1]
		}
	}
	if !validTrace.MatchString(trace) {
		trace = ""
	}
	var session string
	switch {
	case r.Header.Values("X-Trace-Session-Id") != nil:
		session = r.Header.Get("X-Trace-Session-Id")
	case q.Has("trace_session_id"):
		session = q.Get("trace_session_id")
	case bodySession != nil:
		if string(bodySession) == "null" || json.Unmarshal(bodySession, &session) != nil {
			return "", "", errtext.New("trace_session_id must be a string.")
		}
	default:
		return trace, "", nil
	}
	session = strings.TrimSpace(session)
	if session == "" || utf8.RuneCountInString(session) > 200 {
		return "", "", errtext.New("trace_session_id must be 1 to 200 characters after trimming.")
	}
	return trace, session, nil
}
