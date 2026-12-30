package domain

import (
	"strings"
	"testing"
)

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
