// Package mcp contains the wire contract shared by the MCP servers.
package mcp

import (
	"encoding/json"
	"strings"
)

const (
	Latest         = "2025-06-18"
	Default        = "2025-03-26"
	InvalidRequest = -32600
	UnknownMethod  = -32601
	InvalidParams  = -32602
	Internal       = -32603
)

func SupportedProtocol(version string) bool {
	return version == "2024-11-05" || version == Default || version == Latest
}

type Request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  map[string]any  `json:"params"`
}

func (r Request) Error(code int, message string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": r.ID, "error": map[string]any{"code": code, "message": message}}
}

func (r Request) Result(result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": r.ID, "result": result}
}

func (r Request) Notification() bool { return strings.HasPrefix(r.Method, "notifications/") }

func (r Request) Check() map[string]any {
	valid := r.JSONRPC == "2.0"
	switch r.Method {
	case "initialize":
		_, str := r.Params["protocolVersion"].(string)
		_, num := r.Params["protocolVersion"].(json.Number)
		_, caps := r.Params["capabilities"].(map[string]any)
		client, _ := r.Params["clientInfo"].(map[string]any)
		_, name := client["name"].(string)
		_, version := client["version"].(string)
		valid = valid && (str || num) && caps && name && version
	case "tools/call":
		_, name := r.Params["name"].(string)
		args, ok := r.Params["arguments"]
		_, obj := args.(map[string]any)
		valid = valid && name && (!ok || args == nil || obj)
	case "tools/list", "ping", "notifications/initialized", "notifications/cancelled", "notifications/progress", "notifications/roots/list_changed":
	default:
		if r.Unsupported() == "" {
			return r.Error(UnknownMethod, "Method not found")
		}
	}
	if !valid {
		return r.Error(InvalidParams, "Invalid MCP request parameters")
	}
	return nil
}

// These valid MCP requests have no operation on these servers.
func (r Request) Unsupported() string {
	return map[string]string{
		"completion/complete": "CompleteRequest", "logging/setLevel": "SetLevelRequest", "prompts/get": "GetPromptRequest",
		"prompts/list": "ListPromptsRequest", "resources/list": "ListResourcesRequest", "resources/templates/list": "ListResourceTemplatesRequest",
		"resources/read": "ReadResourceRequest", "resources/subscribe": "SubscribeRequest", "resources/unsubscribe": "UnsubscribeRequest",
	}[r.Method]
}

func (r Request) Initialize(description string) map[string]any {
	version, _ := r.Params["protocolVersion"].(string)
	if !SupportedProtocol(version) {
		version = Latest
	}
	return r.Result(map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo": map[string]any{"name": "Dify", "version": "1.21.1"}, "instructions": description})
}
