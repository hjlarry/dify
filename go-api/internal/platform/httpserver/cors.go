package httpserver

import (
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const (
	methods              = "GET, PUT, POST, DELETE, OPTIONS, PATCH"
	exposed              = "X-Version, X-Env, X-Trace-Id, Content-Disposition, X-Dify-Catalog, X-Dify-Engine"
	baseHeaders          = "Content-Type, X-App-Code, X-App-Passport"
	serviceHeaders       = baseHeaders + ", Authorization"
	authenticatedHeaders = serviceHeaders + ", X-CSRF-Token, Idempotency-Key, X-Request-ID, X-Trace-ID"
)

type corsPolicy struct {
	prefix, headers, methods string
	origins                  []string
	credentials              bool
}

func origins(raw string) []string {
	var out []string
	for _, v := range strings.Split(raw, ",") {
		v = strings.TrimSpace(v)
		if v == "*" {
			return []string{v}
		}
		u, err := url.Parse(v)
		if err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil {
			out = append(out, u.Scheme+"://"+u.Host)
		}
	}
	return out
}

// BrowserAccess keeps the client groups independent. In particular, a
// public app's embed origin grants no access to console or inner APIs.
// The guard also applies to preflight requests after the origin is checked.
func BrowserAccess(next http.Handler, c config.Console, guard func(http.Handler) http.Handler) http.Handler {
	var preflight http.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	if guard != nil {
		next, preflight = guard(next), guard(preflight)
	}
	policies := []corsPolicy{
		{"/console/api/", authenticatedHeaders, methods, origins(c.ConsoleOrigins), true},
		{"/api/", authenticatedHeaders, methods, origins(c.WebOrigins), true},
		{"/v1/", serviceHeaders, methods, []string{"*"}, false},
		{"/files/", baseHeaders + ", X-CSRF-Token", methods, []string{"*"}, false},
		{"/triggers/", "Content-Type, Authorization, X-App-Code", methods + ", HEAD", []string{"*"}, false},
		{"/openapi/v1/", "Authorization, Content-Type, X-CSRF-Token, X-Dify-Catalog, X-Dify-Stream-Result, X-Dify-Job-Wait-Seconds, Idempotency-Key, X-Dify-File-Result", "GET, POST, PATCH, DELETE, OPTIONS", origins(c.OpenAPIOrigins), true},
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		for _, p := range policies {
			if !strings.HasPrefix(r.URL.Path, p.prefix) || (p.prefix == "/openapi/v1/" && c.DisableOpenAPI) {
				continue
			}
			h := w.Header()
			h.Add("Vary", "Origin")
			if origin == "" || (!slices.Contains(p.origins, "*") && !slices.Contains(p.origins, origin)) {
				break
			}
			h.Set("Access-Control-Allow-Origin", origin)
			h.Set("Access-Control-Expose-Headers", exposed)
			if p.credentials {
				h.Set("Access-Control-Allow-Credentials", "true")
			}
			// A regular OPTIONS request may itself be a webhook invocation.
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h.Set("Access-Control-Allow-Methods", p.methods)
				h.Set("Access-Control-Allow-Headers", p.headers)
				if p.prefix == "/openapi/v1/" {
					h.Set("Access-Control-Max-Age", "600")
				}
				preflight.ServeHTTP(w, r)
				return
			}
			break
		}
		next.ServeHTTP(w, r)
	})
}
