package domain

import (
	"strings"
	"testing"
)

// spec: knowledge-agent-access/unknown-document
// spec: knowledge-agent-access/error-texts
func TestKnowledgeMCPFailures(t *testing.T) {
	if len(publicFailures.Codes) != 103 || len(publicFailures.Status) != 8 {
		t.Fatal("missing failure definitions")
	}
	for _, code := range publicFailures.Codes {
		failure := Object{"category": "internal", "code": code, "message": "private provider details", "retryPolicy": "manual"}
		body := Object{"failure": failure, "error": Object{"issues": []any{Object{"path": []any{"query"}, "code": "bad_value", "input": "private credential"}}}}
		got := KnowledgeRejection(422, body).Error()
		if !strings.Contains(got, "["+code+"]") || strings.Contains(got, "private") || !strings.HasSuffix(got, "Refused: query.") {
			t.Fatal(got)
		}
		failure["parameters"] = Object{"secret": "private key"}
		if strings.Contains(KnowledgeRejection(422, body).Error(), code) {
			t.Fatal("malformed public failure accepted", code)
		}
	}
	if KnowledgeRejection(500, nil) != ErrRetrieval || KnowledgeRejection(404, nil).Error() != "Not found." {
		t.Fatal("unexpected status mapping")
	}
	if strings.Contains(UnreadableDocument("failed").Error(), "still being processed") {
		t.Fatal("permanent failure")
	}
}

func TestKnowledgeFailureEnvelope(t *testing.T) {
	code, param := publicFailures.Codes[0], publicFailures.Parameters[0]
	for name, bad := range (Object{
		"parameters":   []any{"private"},
		"trace_id":     "line\nbreak",
		"stage":        "Bad Stage",
		"retry_policy": "other",
		"action":       "open",
		"unexpected":   "private",
	}) {
		body := Object{"code": code, "category": "internal", "message": "private", "retry_policy": "manual", "parameters": Object{param: "private"}}
		if got := safeFailure(body); got == "" || strings.Contains(got, "private") {
			t.Fatal(got)
		}
		body[name] = bad
		if got := safeFailure(body); got != "" {
			t.Fatal(name, got)
		}
	}
	for _, bad := range []any{strings.Repeat("文", 257), Object{"text": "private"}} {
		if got := safeFailure(Object{"code": code, "category": "internal", "message": "private", "retryPolicy": "never", "parameters": Object{param: bad}}); got != "" {
			t.Fatal(got)
		}
	}
	issues := []any{Object{"code": "invalid_value", "path": []any{"documents", false, "private"}}, Object{"code": "bad!", "path": []any{"private"}}}
	if names := rejectedFields(Object{"violations": issues}); len(names) > 0 {
		t.Fatal(names)
	}
}
