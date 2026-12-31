package transport_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/identity/transport"
)

const initOpen = `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
const listOpen = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`

func rpcCall(name, args string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":%q,"arguments":%s},"id":0}`, name, args)
}

// spec: openapi-auth/mcp-endpoint-sends-the-client-to-sign-in
// spec: openapi-auth/other-credentials-on-the-mcp-endpoint
// spec: openapi-auth/read-only-sign-in-calls-a-write-operation-over-mcp
func TestOpenMCP(t *testing.T) {
	f := openTest(t)
	f.auth.Config.ServiceAPIURL = "https://api.test/v1/"
	key := f.oauth(f.owner, "dfoa_", "openapi:read", f.tenant).secret
	request := func(key, body string, status int) *httptest.ResponseRecorder {
		return f.request("POST", "/mcp", key, body, status)
	}
	read := rpcCall("dify_read", `{"op":"get.workspace","input":{}}`)
	for _, body := range []string{initOpen, listOpen, read} {
		for _, secret := range []string{"", "dpat_missing"} {
			r := request(secret, body, 401)
			if r.Header().Get("WWW-Authenticate") != `Bearer resource_metadata="https://api.test/v1/.well-known/oauth-protected-resource/openapi/v1/mcp", scope="openapi:read"` || payload(r)["message"] != "invalid bearer" {
				t.Error(r.Header(), r.Body)
			}
		}
	}
	init := payload(request(key, initOpen, 200))["result"].(map[string]any)
	if init["protocolVersion"] != "2024-11-05" || !strings.Contains(init["instructions"].(string), "dify_find") {
		t.Fatal(init)
	}
	tools := payload(request(key, listOpen, 200))["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 5 {
		t.Fatal(tools)
	}
	for _, body := range []string{
		rpcCall("dify_find", `{"query":"workspace"}`),
		rpcCall("dify_find", `{"op":"describe.account"}`),
		rpcCall("dify_skill", `{"file":"SKILL.md"}`),
	} {
		got := payload(request("", body, 200))["result"].(map[string]any)
		if got["isError"] != false || got["structuredContent"] != nil {
			t.Error(body)
		}
	}
	for _, token := range []string{key, f.oauth(f.owner, "dfoa_", "", "").secret, f.pat("all", "all")} {
		direct := payload(f.request("GET", "/workspaces", token, "", 200))
		got := payload(request(token, read, 200))["result"].(map[string]any)
		if direct["data"].([]any)[0].(map[string]any)["id"] != f.tenant || got["isError"] != false || !strings.Contains(got["content"].([]any)[0].(map[string]any)["text"].(string), f.tenant) {
			t.Error(direct, got)
		}
	}
	elsewhere := f.oauth(f.owner, "dfoa_", "openapi:read", f.addMembership())
	blocked := rpcCall("dify_read", fmt.Sprintf(`{"op":"describe.workspace","input":{"workspace_id":%q}}`, f.tenant))
	outside := request(elsewhere.secret, blocked, 200)
	if payload(outside)["result"].(map[string]any)["isError"] != true || !strings.Contains(outside.Body.String(), "workspace_not_granted") || outside.Header().Get("WWW-Authenticate") != "" {
		t.Fatal(outside.Header(), outside.Body)
	}
	write := rpcCall("dify_write", fmt.Sprintf(`{"op":"invite.workspace.member","input":{"workspace_id":%q}}`, f.tenant))
	challenge := request(key, write, 403)
	if challenge.Header().Get("WWW-Authenticate") != `Bearer resource_metadata="https://api.test/v1/.well-known/oauth-protected-resource/openapi/v1/mcp", scope="openapi:write", error="insufficient_scope"` || payload(challenge)["message"] != "insufficient_scope" {
		t.Error(challenge.Header(), challenge.Body)
	}
	for _, body := range []string{
		rpcCall("dify_read", `{"op":"get.workspace","input":{"page":0}}`),
		rpcCall("dify_find", `{"offset":true}`),
		rpcCall("dify_find", `{"op":"switch.workspace"}`),
		rpcCall("dify_find", `{"query":null}`),
		rpcCall("dify_read", `{"op":"delete.workspace.member","input":{}}`),
		rpcCall("dify_write", `{"op":"get.workspace","input":{}}`),
		rpcCall("dify_destructive", `{"op":"delete.account.session","input":{"session_id":"self"}}`),
	} {
		if payload(request(key, body, 200))["result"].(map[string]any)["isError"] != true {
			t.Error(body)
		}
	}
	if payload(request("", rpcCall("unknown", "{}"), 200))["error"].(map[string]any)["code"] != float64(-32602) {
		t.Fatal("unknown tool")
	}
	if payload(request("", `{"method":"resources/list","jsonrpc":"2.0","id":"123"}`, 200))["error"].(map[string]any)["code"] != float64(-32601) {
		t.Fatal("known but unserved")
	}
	if r := request("", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, 202); r.Body.Len() != 0 {
		t.Fatal("notification body")
	}
	f.auth.Config.DisableBearer = true
	request(key, listOpen, 503)
}

func TestOpenMCPRate(t *testing.T) {
	f := openTest(t)
	f.auth.Config.OpenAPIPerMinute = 1
	key := f.pat("all", "all")
	read := rpcCall("dify_read", `{"op":"get.workspace","input":{}}`)
	for i := range 2 {
		r := f.request("POST", "/mcp", key, read, 200)
		result := payload(r)["result"].(map[string]any)
		if result["isError"] != (i > 0) || i > 0 && !strings.Contains(r.Body.String(), "Retry after ") {
			t.Fatal(result)
		}
	}
	if r := f.request("POST", "/mcp", key, initOpen, 429); r.Header().Get("Retry-After") == "" {
		t.Fatal("missing retry header")
	}
}

func TestOpenMCPAdmission(t *testing.T) {
	f := openTest(t)
	for _, tc := range []struct {
		origin, header string
		length         int64
		want           int
	}{
		{"https://untrusted.test", "", 12 << 20, 403}, {"", "", 12 << 20, 413}, {"", "unsupported", -1, 400}, {"https://example.com", "2025-06-18", -1, 200},
	} {
		r := httptest.NewRequest("POST", "http://example.com/openapi/v1/mcp", strings.NewReader(rpcCall("dify_find", "{}")))
		r.Header.Set("Content-Type", "application/json")
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		r.Header.Set("MCP-Protocol-Version", tc.header)
		r.ContentLength = tc.length
		w := httptest.NewRecorder()
		f.handler.ServeHTTP(w, r)
		if w.Code != tc.want || !json.Valid(w.Body.Bytes()) || w.Code == 200 && !strings.Contains(w.Body.String(), "structuredContent") {
			t.Error(tc, w.Code, w.Body)
		}
	}
	f.auth.Config.DisableOpenMCP = true
	mux := http.NewServeMux()
	transport.NewOpenAPI(transport.Console{Auth: f.auth}).Register(mux)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/openapi/v1/mcp", strings.NewReader(listOpen)))
	if w.Code != 404 {
		t.Error(w.Code)
	}
}
