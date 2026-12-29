package transport_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/transport"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
)

func TestMissingMCPServerOpaqueWire(t *testing.T) {
	mux := httpserver.NewMux()
	api := transport.API{Service: &usecase.Service{Auth: &accounts.Console{}, Apps: &repo.Store{}}}
	api.Required = func(h http.HandlerFunc) http.HandlerFunc { return h }
	api.Register(mux)
	const limit = 64 << 10
	for raw, id := range map[string]string{
		`{"id":-0}`: "-0", `{"id":1.2500}`: "1.2500", `{"id":1e+90}`: "1e+90", `{"id":900719925474099312345678901234567890}`: "900719925474099312345678901234567890",
		`{"id":"<>&雪\u2028\u2029"}`: `"<>&雪\u2028\u2029"`, `{"id":"\ud83d\ude03"}`: `"😃"`, `{"id":"\ud800"}`: "null", `{"id":"\\ud800"}`: `"\\ud800"`,
		`{"id":"\udc00"}`: "null", `{"id":"\ud800\u5555"}`: "null", `{"id":true}`: "null", `{"id":[1]}`: "null", `{"id":{}}`: "null", `{"id":NaN}`: "null",
		`{"id":1}{}`: "null", `{"id":null}`: "null", `{}`: "null", `[{"id":1}]`: "null", `{"ID":1}`: "null", `{"id":1,"id":2}`: "2", "{\"id\":\"\xff\"}": "null",
		`{"id":1,"s":"` + strings.Repeat("[", 99) + `\"}"}`: "1", `{"id":1,"n":` + strings.Repeat("[", 63) + strings.Repeat("]", 63) + "}": "1",
		`{"id":1,"n":` + strings.Repeat("[", 64) + strings.Repeat("]", 64) + "}": "null", `{"id":1}` + strings.Repeat(" ", limit-8): "1", `{"id":1}` + strings.Repeat(" ", 2*limit): "null",
	} {
		for _, chunked := range []bool{false, true} {
			reader := strings.NewReader(raw)
			req := httptest.NewRequest("POST", "/mcp/server/invalid/mcp", reader)
			if chunked {
				req.ContentLength = -1
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			want := `{"error":{"code":-32600,"message":"Server Not Found"},"id":` + id + `,"jsonrpc":"2.0"}`
			if w.Code != 404 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Content-Type") != "application/json" || w.Body.String() != want {
				t.Fatalf("payload %.64q, want %s, got %d %s", raw, want, w.Code, w.Body.String())
			}
			if consumed := len(raw) - reader.Len(); consumed > limit+1 || !chunked && len(raw) > limit && consumed != 0 {
				t.Fatal("read beyond limit", consumed)
			}
		}
	}
}
