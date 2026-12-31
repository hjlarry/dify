package transport_test

import (
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// spec: knowledge-agent-access/feature-disabled
func TestMCPDiscovery(t *testing.T) {
	f := fixture(t)
	cfg := &f.auth.Config
	const api = "https://api.example/edge"
	const web = "https://console.example/ui"
	const resource = "/.well-known/oauth-protected-resource"
	const server = "/.well-known/oauth-authorization-server"
	cfg.ServiceAPIURL = api + "/"
	cfg.ConsoleWebURL = web + "/"
	discover := func(path string, enabled bool) map[string]any {
		t.Helper()
		if !enabled {
			w := f.expect("GET", path, "", nil, 404)
			if payload(w)["error"] != "not_found" || w.Header().Get("Access-Control-Allow-Origin") != "" {
				t.Fatal(path, w.Body)
			}
			return nil
		}
		w := f.expect("GET", path, "", nil, 200)
		if w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Fatal(w.Header())
		}
		return payload(w)
	}
	for mask := range 64 {
		cfg.KnowledgeFS = mask&1 != 0
		cfg.DisableKnowledgeMCP = mask&2 != 0
		cfg.DisableOpenAPI = mask&4 != 0
		cfg.DisableBearer = mask&8 != 0
		cfg.DisableOpenMCP = mask&16 != 0
		cfg.DisableOAuthRegistration = mask&32 != 0
		knowledge, open := mask&3 == 1, mask&28 == 0
		for _, path := range []string{"", domain.KnowledgeResource, domain.OriginalKnowledgeResource, domain.OpenAPIResource} {
			name, scopes, enabled := "Dify Knowledge", []any{"knowledge:read"}, knowledge
			if path == domain.OpenAPIResource {
				name, scopes, enabled = "Dify", []any{"openapi:read", "openapi:write"}, open
			}
			got := discover(resource+path, enabled)
			if path == "" {
				path = domain.OriginalKnowledgeResource
			}
			if enabled && !reflect.DeepEqual(got, map[string]any{"resource": api + path, "authorization_servers": []any{api}, "bearer_methods_supported": []any{"header"}, "resource_name": name, "scopes_supported": scopes}) {
				t.Fatal(mask, path, got)
			}
		}
		got := discover(server, open || knowledge)
		if got == nil {
			continue
		}
		scopes := []any{}
		if knowledge {
			scopes = append(scopes, "knowledge:read")
		}
		if open {
			scopes = append(scopes, "openapi:read", "openapi:write")
		}
		if !reflect.DeepEqual(got["scopes_supported"], scopes) || got["issuer"] != api || got["authorization_endpoint"] != web+"/account/mcp/authorize" || got["token_endpoint"] != api+"/openapi/v1/oauth/token" || got["revocation_endpoint"] != api+"/openapi/v1/oauth/revoke" || got["client_id_metadata_document_supported"] != true || got["authorization_response_iss_parameter_supported"] != true || !reflect.DeepEqual(got["code_challenge_methods_supported"], []any{"S256"}) {
			t.Fatal(mask, got)
		}
		if reg, ok := got["registration_endpoint"]; ok == cfg.DisableOAuthRegistration || ok && reg != api+"/openapi/v1/oauth/register" {
			t.Fatal(mask, reg)
		}
	}
	discover(resource+"/unknown", false)
	cfg.DisableBearer = false
	cfg.DisableOpenAPI = false
	cfg.DisableOpenMCP = false
	cfg.ServiceAPIURL = ""
	cfg.TrustedProxyCIDRs = "10.0.0.0/8"
	for ip, want := range map[string]string{"10.0.1.1:4511": "https", "192.0.2.1:4755": "http"} {
		r := httptest.NewRequest("GET", "http://example.org:8080"+server, nil)
		r.RemoteAddr = ip
		r.Header.Set("X-Forwarded-Proto", "https")
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, r)
		if payload(w)["issuer"] != want+"://example.org:8080" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(w.Body, w.Header())
		}
	}
	cfg.ServiceAPIURL = api
	cfg.ConsoleWebURL = ""
	w := f.expect("GET", server, "", nil, 200)
	if w.Header().Get("Cache-Control") != "no-store" || payload(w)["authorization_endpoint"] != "https://studio.example.org/account/mcp/authorize" {
		t.Fatal(w.Body, w.Header())
	}
}
