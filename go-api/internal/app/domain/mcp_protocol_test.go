package domain

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMCPParameterSchema(t *testing.T) {
	p := Publication{Mode: "workflow", Workflow: "published", Name: "echo", Description: "server", Parameters: `{"choice":"Pick a value","config":"settings","query":"ignored"}`,
		Graph: `{"nodes":[{"data":{"type":"trigger-plugin"}},{"data":{"type":"start","variables":[
 {"variable":"choice","type":"select","options":["a","b"],"required":true},
 {"variable":"blob","type":"file","required":true},{"variable":"files","type":"file-list"},{"variable":"flag","type":"checkbox"},
 {"variable":"config","type":"json_object","required":true,"json_schema":{"description":"unused","properties":{"foo":{"type":"number"}},"required":["foo"],"additionalProperties":false}}
 ]}}]}`}
	for _, version := range []string{MCPDefault, "2024-11-05", MCPLatest} {
		v, err := p.Tools(version)
		if err != nil {
			t.Fatal(err)
		}
		tool := v["tools"].([]View)[0]
		want := `{"type":"object","properties":{"choice":{"description":"Pick a value","type":"string","enum":["a","b"]},"flag":{"description":"","type":"boolean"},"config":{"description":"settings","type":"object","properties":{"foo":{"type":"number"}},"required":["foo"],"additionalProperties":false}},"required":["choice","config"]}`
		raw, _ := json.Marshal(tool["inputSchema"])
		var schema, expected any
		if json.Unmarshal(raw, &schema) != nil || json.Unmarshal([]byte(want), &expected) != nil || !reflect.DeepEqual(schema, expected) {
			t.Fatalf("got %s, want %s", raw, want)
		}
		if (tool["outputSchema"] != nil) != (version == MCPLatest) || (tool["title"] == "echo") != (version == MCPLatest) || tool["description"] != "server" || tool["name"] != "echo" {
			t.Fatal(tool)
		}
	}
	p.Mode, p.ModelConfig, p.Form = "agent-chat", "model", `[{"paragraph":{"variable":"notes","required":true}},{"type":"number","number":{"variable":"n"}},{"external_data_tool":{"variable":"tool"}}]`
	v, err := p.Tools(MCPDefault)
	if err != nil || !p.Ready() {
		t.Fatal(v, err)
	}
	schema := v["tools"].([]View)[0]["inputSchema"].(View)
	if !reflect.DeepEqual(schema["required"], []string{"query", "notes"}) || len(schema["properties"].(View)) != 3 || schema["properties"].(View)["n"].(View)["type"] != "number" {
		t.Fatal(schema)
	}
	p.Form = `[{"bogus":{"variable":"x"}}]`
	if _, err = p.Tools(MCPDefault); err == nil {
		t.Fatal("unexpected variable type accepted")
	}
	p.Mode = "advanced-chat"
	p.Workflow = ""
	if p.Ready() {
		t.Fatal("missing published workflow")
	}
}

func TestMCPProtocolNegotiation(t *testing.T) {
	for _, v := range []string{"2024-11-05", MCPDefault, MCPLatest, "future"} {
		req := RPCRequest{JSONRPC: "2.0", ID: json.RawMessage("0"), Method: "initialize", Params: map[string]any{"protocolVersion": v, "clientInfo": map[string]any{"name": "test", "version": "0"}, "capabilities": map[string]any{}}}
		if req.Check() != nil {
			t.Fatal(v, req.Check())
		}
		want := v
		if v == "future" {
			want = MCPLatest
		}
		response := req.Initialize("description")["result"].(View)
		if response["protocolVersion"] != want || response["instructions"] != "description" || response["capabilities"].(View)["tools"].(View)["listChanged"] != false {
			t.Fatal(response)
		}
	}
	for method, code := range map[string]int{"x": MCPUnknownMethod, "initialize": MCPInvalidParams, "tools/call": MCPInvalidParams} {
		req := RPCRequest{JSONRPC: "2.0", Method: method}
		if req.Check()["error"].(View)["code"] != code {
			t.Fatal(req)
		}
	}
}
