package transport_test

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/knowledge/transport"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
)

// spec: knowledge-agent-access/list-tools
// spec: knowledge-agent-access/attempt-to-write
// spec: knowledge-agent-access/unsupported-protocol-version
// spec: knowledge-agent-access/messages-notifications-and-other-methods
// spec: knowledge-agent-access/malformed-body
// spec: knowledge-agent-access/unknown-tool-or-method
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
	names := map[string]bool{}
	for _, raw := range tools {
		tool := raw.(map[string]any)
		annotations := tool["annotations"].(map[string]any)
		if annotations["destructiveHint"] != false || annotations["readOnlyHint"] != true || annotations["idempotentHint"] != true {
			t.Fatal(annotations)
		}
		names[tool["name"].(string)] = true
	}
	want := []string{"list_knowledge_bases", "search", "grep", "browse", "read_path", "list_documents", "get_document", "get_document_outline", "read_document", "read_chunk", "list_tidy_findings"}
	if len(tools) != len(want) {
		t.Fatal(names)
	}
	for _, name := range want {
		if !names[name] {
			t.Fatal("missing tool", name)
		}
	}
	for _, name := range []string{"delete_document", "upload"} {
		reply := call(`{"jsonrpc":"2.0","method":"tools/call","id":1,"params":{"name":"`+name+`"}}`, "", 200)
		e := reply["error"].(map[string]any)
		if e["code"] != float64(-32602) || e["message"] != "Unknown tool: "+name {
			t.Fatal(e)
		}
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

// spec: knowledge-agent-access/snake-case-argument
// spec: knowledge-agent-access/out-of-range-limit
// spec: knowledge-agent-access/path-outside-the-readable-roots
// spec: knowledge-agent-access/search-arguments
// spec: knowledge-agent-access/grep-browse-and-read-path-arguments
// spec: knowledge-agent-access/document-tool-arguments
// spec: knowledge-agent-access/tidy-findings-arguments
// spec: knowledge-agent-access/error-texts
func TestKnowledgeToolArguments(t *testing.T) {
	// An empty selection cannot read the service. Valid input reaches the
	// access check, whereas malformed input must fail before that point.
	a := transport.API{Service: &usecase.Service{Auth: &accounts.Console{}}}
	type args = map[string]any
	check := func(tool string, fields args, invalid string) {
		t.Helper()
		if fields["knowledge_base_id"] == nil {
			fields["knowledgeBaseId"] = "id"
		}
		raw, err := json.Marshal(args{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": args{"name": tool, "arguments": fields}})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		a.ServeMCP(w, httptest.NewRequest("POST", "/mcp/knowledge", nil), identity.KnowledgeConnection{Enabled: true}, "https://studio", raw)
		var rpc struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &rpc); err != nil || w.Code != 200 || !rpc.Result.IsError || len(rpc.Result.Content) != 1 {
			t.Fatal(tool, w.Body, err)
		}
		text := rpc.Result.Content[0].Text
		if invalid != "" {
			if !strings.HasPrefix(text, "Invalid arguments: ") || !strings.Contains(text, invalid+":") {
				t.Errorf("%s should reject %s: %s", tool, invalid, text)
			}
		} else if !strings.Contains(text, "is not available to this connection") {
			t.Errorf("%s did not reach authorization: %s", tool, text)
		}
	}
	check("list_documents", args{"knowledge_base_id": "id"}, "knowledge_base_id")
	for _, mode := range []string{"fast", "deep", "research"} {
		check("search", args{"query": strings.Repeat("文", 4000), "mode": mode, "maxResults": 50}, "")
	}
	check("search", args{"query": "x", "maxResults": 1}, "")
	check("search", args{"query": ""}, "query")
	check("search", args{"query": strings.Repeat("文", 4001)}, "query")
	check("search", args{"query": "x", "mode": "other"}, "mode")
	for _, n := range []int{0, 51, 500} {
		check("search", args{"query": "x", "maxResults": n}, "maxResults")
	}
	for tool, max := range map[string]int{"grep": 50, "list_documents": 100, "browse": 100} {
		for _, n := range []int{0, 1, max, max + 1} {
			input := args{"limit": n, "cursor": "next"}
			if tool == "grep" {
				input["pattern"] = strings.Repeat("文", 1000)
			}
			bad := ""
			if n < 1 || n > max {
				bad = "limit"
			}
			check(tool, input, bad)
		}
	}
	check("grep", args{"pattern": strings.Repeat("文", 1001)}, "pattern")
	check("grep", args{"path": "/knowledge", "pattern": "term"}, "")
	for _, path := range []string{"/workspaces", "/knowledge-base", "/sources", "/evidence"} {
		check("browse", args{"path": path}, "path")
	}
	check("read_path", args{"path": "/knowledge/file", "cursor": "next"}, "")
	check("read_path", args{"path": "/workspaces/file"}, "path")
	for _, name := range []string{"get_document", "get_document_outline", "read_document"} {
		check(name, args{"documentId": "d"}, "")
		check(name, args{"documentId": strings.Repeat("x", 65)}, "documentId")
	}
	check("read_document", args{"documentId": "d", "revision": 0}, "revision")
	check("read_document", args{"documentId": "d", "revision": 1, "cursor": "next"}, "")
	check("read_chunk", args{"nodeId": "node"}, "")
	check("read_chunk", args{"nodeId": ""}, "nodeId")
	check("list_tidy_findings", args{"kind": "duplicate", "status": "open", "cursor": strings.Repeat("a", 64)}, "")
	check("list_tidy_findings", args{"kind": "other"}, "kind")
	check("list_tidy_findings", args{"status": "other"}, "status")
	check("list_tidy_findings", args{"cursor": "short"}, "cursor")
}
