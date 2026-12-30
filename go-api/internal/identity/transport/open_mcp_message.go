package transport

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

func openOriginAllowed(r *http.Request, configured string) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	origin := strings.TrimRight(origins[0], "/")
	for _, allowed := range strings.Split(configured, ",") {
		if origin != "" && origin == strings.TrimRight(strings.TrimSpace(allowed), "/") {
			return true
		}
	}
	parts, err := url.Parse(origin)
	return err == nil && (parts.Scheme == "http" || parts.Scheme == "https") && parts.User == nil && parts.Host == r.Host
}

func rpcID(value any) bool {
	switch id := value.(type) {
	case string:
		return true
	case json.Number:
		return !strings.ContainsAny(string(id), ".eE")
	}
	return false
}

func openMessage(raw []byte, version string) (mcp.Request, string, int, map[string]any) {
	var value any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if json.Valid(raw) {
		_ = dec.Decode(&value)
	}
	body, isObject := value.(map[string]any)
	id, present := body["id"]
	req := mcp.Request{}
	if rpcID(id) {
		req.ID, _ = json.Marshal(id)
	}
	req.Method, _ = body["method"].(string)
	req.JSONRPC, _ = body["jsonrpc"].(string)
	req.Params, _ = body["params"].(map[string]any)
	if version == "" || req.Method == "initialize" {
		version = mcp.Default
	}
	if !mcp.SupportedProtocol(version) {
		return req, version, 400, req.Error(mcp.InvalidRequest, "Unsupported MCP-Protocol-Version: "+version)
	}
	if _, batch := value.([]any); batch {
		return req, version, 400, req.Error(mcp.InvalidRequest, "Batch requests are not supported")
	}
	if !isObject {
		return req, version, 400, req.Error(-32700, "The body is not a JSON object")
	}
	// Even malformed notifications must not elicit a JSON-RPC response.
	if !present {
		return req, version, 202, nil
	}
	if req.JSONRPC != "2.0" {
		return req, version, 400, req.Error(mcp.InvalidRequest, "jsonrpc must be 2.0")
	}
	if _, ok := body["method"].(string); !ok {
		return req, version, 400, req.Error(mcp.InvalidRequest, "method must be a string")
	}
	if req.ID == nil {
		return req, version, 400, req.Error(mcp.InvalidRequest, "id must be an integer or a string")
	}
	if invalid := req.Check(); invalid != nil {
		return req, version, 400, invalid
	}
	if body["params"] != nil && req.Params == nil || !openParams(req) {
		return req, version, 400, req.Error(mcp.InvalidParams, "Invalid MCP request parameters")
	}
	if req.Notification() {
		return req, version, 202, nil
	}
	return req, version, 200, nil
}

// Validate known client messages even when this server doesn't implement
// their method. Invalid parameters and unserved methods have distinct errors.
func openParams(req mcp.Request) bool {
	p := req.Params
	isString := func(value any) bool { _, ok := value.(string); return ok }
	if p["_meta"] != nil {
		if _, ok := p["_meta"].(map[string]any); !ok {
			return false
		}
	}
	switch req.Method {
	case "tools/list", "prompts/list", "resources/list", "resources/templates/list":
		return p["cursor"] == nil || isString(p["cursor"])
	case "prompts/get":
		fields, ok := p["arguments"].(map[string]any)
		for _, item := range fields {
			if !isString(item) {
				return false
			}
		}
		return isString(p["name"]) && (p["arguments"] == nil || ok)
	case "resources/read", "resources/subscribe", "resources/unsubscribe":
		return isString(p["uri"])
	case "completion/complete":
		ref, _ := p["ref"].(map[string]any)
		arg, _ := p["argument"].(map[string]any)
		return (ref["type"] == "ref/prompt" && isString(ref["name"]) || ref["type"] == "ref/resource" && isString(ref["uri"])) && isString(arg["name"]) && isString(arg["value"])
	case "logging/setLevel":
		switch p["level"] {
		case "debug", "info", "notice", "warning", "error", "critical", "alert", "emergency":
			return true
		}
		return false
	case "notifications/cancelled":
		return rpcID(p["requestId"]) && (p["reason"] == nil || isString(p["reason"]))
	case "notifications/progress":
		for _, key := range []string{"progress", "total"} {
			if key == "total" && p[key] == nil {
				continue
			}
			switch v := p[key].(type) {
			case json.Number, bool:
			case string:
				if _, err := strconv.ParseFloat(v, 64); err != nil {
					return false
				}
			default:
				return false
			}
		}
		return rpcID(p["progressToken"])
	}
	return true
}
