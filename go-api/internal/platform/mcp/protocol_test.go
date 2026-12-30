package mcp

import (
	"encoding/json"
	"testing"
)

func TestMCPProtocolNegotiation(t *testing.T) {
	for _, v := range []string{"2024-11-05", Default, Latest, "future"} {
		req := Request{JSONRPC: "2.0", ID: json.RawMessage("0"), Method: "initialize", Params: map[string]any{"protocolVersion": v, "clientInfo": map[string]any{"name": "test", "version": "0"}, "capabilities": map[string]any{}}}
		if req.Check() != nil {
			t.Fatal(v, req.Check())
		}
		want := v
		if v == "future" {
			want = Latest
		}
		response := req.Initialize("description")["result"].(map[string]any)
		if response["protocolVersion"] != want || response["instructions"] != "description" || response["capabilities"].(map[string]any)["tools"].(map[string]any)["listChanged"] != false {
			t.Fatal(response)
		}
	}
	for method, code := range map[string]int{"x": UnknownMethod, "initialize": InvalidParams, "tools/call": InvalidParams} {
		req := Request{JSONRPC: "2.0", Method: method}
		if req.Check()["error"].(map[string]any)["code"] != code {
			t.Fatal(req)
		}
	}
}
