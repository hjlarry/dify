package transport

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestConsoleProductError(t *testing.T) {
	for status, code := range map[int]string{400: "invalid_request", 403: "access_denied", 404: "resource_not_found", 409: "conflict", 413: "request_too_large", 422: "request_rejected", 429: "rate_limit_exceeded", 503: "operation_unavailable", 504: "timeout", 502: "upstream_unavailable"} {
		w := httptest.NewRecorder()
		writeProductError(w, domain.ProductError(status, object{"failure": object{"category": "conflict", "code": "DOCUMENT_COMPILATION_FAILED", "message": "secret", "retry_policy": "manual", "trace_id": "ref-4"}, "source": "secret"}, true))
		var body object
		want := status
		if want == 502 {
			want = 503
		}
		if w.Code != want || strings.Contains(w.Body.String(), "secret") || json.Unmarshal(w.Body.Bytes(), &body) != nil || body["code"] != "knowledge_fs_"+code || body["status"] != float64(want) {
			t.Fatal(status, w.Code, w.Body)
		}
		for _, k := range []string{"details", "failure"} {
			f, ok := body[k].(object)
			if !ok || f["message"] != body["message"] || f["traceId"] != "ref-4" || f["retryPolicy"] != "manual" {
				t.Fatal(body)
			}
		}
	}
	for err, code := range map[error]string{domain.ErrProductSpace: "space_not_found", domain.ProductError(404, nil, false): "upstream_unavailable", context.DeadlineExceeded: "upstream_unavailable", domain.SpaceRejection(413): "request_too_large"} {
		w := httptest.NewRecorder()
		writeProductError(w, err)
		if !strings.Contains(w.Body.String(), "knowledge_fs_"+code) || strings.Contains(w.Body.String(), "details") {
			t.Fatal(err, w.Body)
		}
	}
}
