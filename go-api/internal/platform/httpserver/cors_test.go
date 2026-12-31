package httpserver

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func TestClientPreflight(t *testing.T) {
	t.Setenv("CONSOLE_WEB_URL", "https://console.example.org/console")
	t.Setenv("CONSOLE_CORS_ALLOW_ORIGINS", "")
	t.Setenv("WEB_API_CORS_ALLOW_ORIGINS", "https://site.example.org, https://second.example.org")
	t.Setenv("OPENAPI_CORS_ALLOW_ORIGINS", "https://tools.example.org")
	h := BrowserAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }), config.LoadFromEnv().Console, nil)
	for _, c := range []struct {
		path, host, header  string
		allowed, credential bool
	}{
		{"/console/api/login", "console", "X-CSRF-Token", true, true},
		{"/console/api/login", "console.example.org.bad", "", false, false},
		{"/console/api/login", "site", "", false, false},
		{"/api/passport", "second", "X-App-Passport", true, true},
		{"/api/passport", "console", "", false, false},
		{"/inner/api/health", "console", "", false, false},
		{"/files/a/file-preview", "any", "X-App-Code", true, false},
		{"/v1/workflows/run", "any", "Authorization", true, false},
		{"/triggers/plugin/test", "any", "Content-Type", true, false},
		{"/openapi/v1/apps", "tools", "X-Dify-Catalog", true, true},
		{"/openapi/v1/apps", "any", "", false, false},
	} {
		origin := "https://" + c.host + ".example.org"
		for _, method := range []string{"OPTIONS", "POST"} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(method, c.path, nil)
			r.Header.Set("Origin", origin)
			if method == "OPTIONS" {
				r.Header.Set("Access-Control-Request-Method", "POST")
			}
			h.ServeHTTP(w, r)
			headers := w.Header()
			want := 401
			if method == "OPTIONS" && c.allowed {
				want = 204
				if !strings.Contains(headers.Get("Access-Control-Allow-Headers"), c.header) {
					t.Error(c, headers)
				}
			}
			if w.Code != want || (headers.Get("Access-Control-Allow-Origin") == origin) != c.allowed || (headers.Get("Access-Control-Allow-Credentials") == "true") != c.credential {
				t.Error(c, w.Code, headers)
			}
		}
	}
	r := httptest.NewRequest("OPTIONS", "/triggers/webhook/test", nil)
	r.Header.Set("Origin", "https://other.example.org")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Error("swallowed trigger", w.Code)
	}
}
