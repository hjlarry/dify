package httpserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHealthEndpoints(t *testing.T) {
	mux := NewMux()
	for _, path := range []string{"/health", "/healthz"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d want=200", path, rec.Code)
		}
		var body map[string]string
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s invalid json: %v", path, err)
		}
		if body["status"] != "ok" {
			t.Fatalf("%s body=%v want status=ok", path, body)
		}
	}
}

func TestWriteErrorEnvelope(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, http.StatusForbidden, "app_not_found", "The app no longer exists.")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status=%d want=403", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type %q", got)
	}
	var body ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if body.Code != "app_not_found" || body.Status != http.StatusForbidden || body.Message == "" {
		t.Fatalf("unexpected error envelope: %+v", body)
	}
}

func TestAccessErrorWireBytes(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteAccessError(rec, 401, "unauthorized", "缺少 <key> &\u2028\u2029")
	if rec.Code != 401 || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Type") != "application/json" ||
		rec.Body.String() != `{"code":"unauthorized","message":"缺少 <key> &\u2028\u2029","status":401}` {
		t.Fatal(rec.Code, rec.Header(), rec.Body.String())
	}
}
