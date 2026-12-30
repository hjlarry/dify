package transport_test

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

func TestKnowledgeMCPProtocol(t *testing.T) {
	a := transport.API{Service: &usecase.Service{Auth: &accounts.Console{}}}
	call := func(message, protocol string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/mcp/knowledge", nil)
		if protocol != "" {
			r.Header.Set("MCP-Protocol-Version", protocol)
		}
		a.ServeMCP(w, r, identity.KnowledgeConnection{Enabled: true}, "https://studio", []byte(message))
		if w.Code != status {
			t.Fatalf("%q %d want %d", message, w.Code, status)
		}
		var rpc map[string]any
		if status == 202 {
			if w.Body.Len() != 0 {
				t.Fatal(w.Body)
			}
			return nil
		}
		if err := json.Unmarshal(w.Body.Bytes(), &rpc); err != nil || rpc["jsonrpc"] != "2.0" {
			t.Fatal(w.Body, err)
		}
		return rpc
	}
	for _, tc := range []struct {
		raw, header  string
		status, code int
		id           any
	}{
		{"{", "", 400, -32700, nil}, {" ", "", 400, -32700, nil}, {"", "", 400, -32600, nil}, {"null", "", 400, -32600, nil}, {"[]", "", 400, -32600, nil},
		{`{}`, "", 200, -32600, nil}, {`{"method":false,"id":"rpc"}`, "", 200, -32600, "rpc"},
		{`{"method":"ping","id":7}`, "other", 400, -32600, 7.0},
		{`{"method":"notifications/initialized"}`, "other", 400, -32600, nil},
		{`{"method":"other","id":"x"}`, "", 200, -32601, "x"},
		{`{"method":"tools/call","id":1,"params":null}`, "", 200, -32602, 1.0},
		{`{"method":"tools/call","id":null,"params":{"name":"unknown"}}`, "", 200, -32602, nil},
	} {
		rpc := call(tc.raw, tc.header, tc.status)
		e, ok := rpc["error"].(map[string]any)
		if !ok || e["code"] != float64(tc.code) || rpc["id"] != tc.id || e["message"] == "" {
			t.Fatal(tc, rpc)
		}
	}
	call(`{"method":"tools/call"}`, "", 202)
	call(`{"method":"unknown"}`, "", 202)
	rpc := call(`{"method":"ping","id":null}`, "2024-11-05", 200)
	if !reflect.DeepEqual(rpc["result"], map[string]any{}) {
		t.Fatal(rpc)
	}
	for requested, expected := range map[string]string{"": "2025-06-18", "2024-11-05": "2024-11-05", "2025-03-26": "2025-03-26", "2028-01-02": "2025-06-18"} {
		result := call(`{"method":"initialize","id":0,"params":{"protocolVersion":"`+requested+`"}}`, "other", 200)["result"].(map[string]any)
		if result["protocolVersion"] != expected || result["instructions"] == nil || result["serverInfo"] == nil {
			t.Fatal(requested, result)
		}
	}
	tools := call(`{"method":"tools/list","id":1}`, "", 200)["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 11 {
		t.Fatal(len(tools))
	}
	for _, args := range []string{"null", "false", "0", `""`, "{}", "[]", "true", "[1]"} {
		result := call(`{"method":"tools/call","id":0,"params":{"name":"list_knowledge_bases","arguments":`+args+`}}`, "", 200)["result"].(map[string]any)
		content := result["content"].([]any)[0].(map[string]any)
		if args == "true" || args == "[1]" {
			if result["isError"] != true || result["structuredContent"] != nil {
				t.Fatal(args, result)
			}
		} else {
			if result["isError"] != nil || content["text"] != `{"knowledgeBases": []}` {
				t.Fatal(args, result)
			}
			var decoded map[string]any
			if err := json.Unmarshal([]byte(content["text"].(string)), &decoded); err != nil || !reflect.DeepEqual(decoded, result["structuredContent"]) {
				t.Fatal(result, err)
			}
		}
	}
}
