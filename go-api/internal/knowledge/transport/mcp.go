package transport

import (
	"bytes"
	"encoding/json"
	"net/http"

	identity "github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/mcp"
	"github.com/langgenius/dify/go-api/internal/platform/pyjson"
)

// ServeMCP receives an authenticated connection and a bounded request.
// This MCP server accepts legacy clients without a jsonrpc version field.
func (a API) ServeMCP(w http.ResponseWriter, r *http.Request, conn identity.KnowledgeConnection, console string, body []byte) {
	var request mcp.Request
	if len(body) == 0 {
		body = []byte("null")
	}
	if !json.Valid(body) {
		httpserver.WriteJSON(w, 400, request.Error(-32700, "Parse error"))
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		httpserver.WriteJSON(w, 400, request.Error(mcp.InvalidRequest, "Invalid request"))
		return
	}
	request.ID = fields["id"]
	var method *string
	valid := json.Unmarshal(fields["method"], &method) == nil && method != nil
	if valid {
		request.Method = *method
	}
	if version := r.Header.Get("MCP-Protocol-Version"); request.Method != "initialize" && version != "" && !mcp.SupportedProtocol(version) {
		httpserver.WriteJSON(w, 400, request.Error(mcp.InvalidRequest, "Unsupported MCP-Protocol-Version: "+version))
		return
	}
	if !valid {
		httpserver.WriteJSON(w, 200, request.Error(mcp.InvalidRequest, "Invalid request"))
		return
	}
	if request.ID == nil {
		w.WriteHeader(202)
		return
	}
	if raw := fields["params"]; len(raw) > 0 {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if d.Decode(&request.Params) != nil {
			request.Params = nil
		}
	}
	var response any
	switch request.Method {
	case "initialize":
		version, _ := request.Params["protocolVersion"].(string)
		if !mcp.SupportedProtocol(version) {
			version = mcp.Latest
		}
		response = request.Result(domain.Object{"protocolVersion": version, "capabilities": domain.Object{"tools": domain.Object{"listChanged": false}}, "serverInfo": domain.KnowledgeMCP.ServerInfo, "instructions": domain.KnowledgeMCP.Instructions})
	case "ping":
		response = request.Result(domain.Object{})
	case "tools/list":
		response = request.Result(domain.Object{"tools": domain.KnowledgeMCP.Tools})
	case "tools/call":
		name, ok := request.Params["name"].(string)
		if !ok {
			response = request.Error(mcp.InvalidParams, "params.name is required")
			break
		}
		if !domain.ValidKnowledgeTool(name) {
			response = request.Error(mcp.InvalidParams, "Unknown tool: "+name)
			break
		}
		args := knowledgeMCPArgs(request.Params["arguments"])
		out, failure := a.Service.CallKnowledge(r.Context(), conn, console, name, args)
		response = request.Result(knowledgeMCPResult(out, failure))
	default:
		response = request.Error(mcp.UnknownMethod, "Method not found: "+request.Method)
	}
	httpserver.WriteJSON(w, 200, response)
}

func knowledgeMCPArgs(value any) any {
	switch v := value.(type) {
	case nil:
		return domain.Object{}
	case bool:
		if !v {
			return domain.Object{}
		}
	case string:
		if v == "" {
			return domain.Object{}
		}
	case []any:
		if len(v) == 0 {
			return domain.Object{}
		}
	case json.Number:
		if n, err := v.Float64(); err == nil && n == 0 {
			return domain.Object{}
		}
	}
	return value
}

func knowledgeMCPResult(out domain.Object, failure string) domain.Object {
	result := domain.Object{}
	text := failure
	if failure != "" {
		result["isError"] = true
	} else {
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(out); err != nil {
			return knowledgeMCPResult(nil, "The knowledge service is temporarily unavailable; retry shortly.")
		}
		text = pyjson.Format(buf.Bytes(), false)
		result["structuredContent"] = out
	}
	result["content"] = []domain.Object{{"type": "text", "text": text}}
	return result
}
