package transport

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

func (c Console) mcpChallenge(r *http.Request, path, scope, reason string) string {
	challenge := `Bearer resource_metadata="` + c.mcpURLs(r).issuer + resourceMetadata + path + `", scope="` + scope + `"`
	if reason != "" {
		challenge += `, error="` + reason + `"`
	}
	return challenge
}

func (o *OpenAPI) unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", o.mcpChallenge(r, domain.OpenAPIResource, "openapi:read", ""))
	httpserver.WriteError(w, 401, "unauthorized", "invalid bearer")
}

func (o *OpenAPI) serveMCP(w http.ResponseWriter, r *http.Request) {
	const bodyLimit = 11 << 20
	if !openOriginAllowed(r, o.Auth.Config.OpenAPIOrigins) {
		httpserver.WriteJSON(w, 403, mcp.Request{}.Error(mcp.InvalidRequest, "Origin not allowed"))
		return
	}
	var raw []byte
	if isJSON(r.Header.Get("Content-Type")) {
		if r.ContentLength > bodyLimit {
			httpserver.WriteJSON(w, 413, mcp.Request{}.Error(mcp.InvalidRequest, "Request body too large"))
			return
		}
		raw, _ = io.ReadAll(io.LimitReader(r.Body, bodyLimit))
	}
	rpc, version, status, failure := openMessage(raw, r.Header.Get("MCP-Protocol-Version"))
	if status == 202 {
		w.WriteHeader(status)
		return
	}
	if failure != nil {
		httpserver.WriteJSON(w, status, failure)
		return
	}
	token := openToken(r)
	var reply any
	switch rpc.Method {
	case "ping":
		reply = rpc.Result(struct{}{})
	case "initialize", "tools/list":
		if _, err := o.Auth.OpenBearer(r.Context(), token); err != nil {
			var e *domain.Rejection
			if errors.As(err, &e) && e.Status == 401 {
				o.unauthorized(w, r)
			} else {
				openAuthError(w, err)
			}
			return
		}
		if rpc.Method == "initialize" {
			reply = rpc.Initialize(mcpGuide.Instructions)
		} else {
			reply = rpc.Result(map[string]any{"tools": mcpGuide.Tools})
		}
	case "tools/call":
		name := rpc.Params["name"].(string)
		args, _ := rpc.Params["arguments"].(map[string]any)
		switch name {
		case "dify_skill":
			reply = rpc.Result(skillGuide(args["file"]))
		case "dify_find":
			reply = rpc.Result(o.callableOps(token).discover(args, version, o.Auth.Config.OpenMCPResultLimit))
		case "dify_read", "dify_write", "dify_destructive":
			result, ok := o.callTool(w, r, name, args, version)
			if !ok {
				return
			}
			reply = rpc.Result(result)
		default:
			reply = rpc.Error(mcp.InvalidParams, "Unknown tool: "+name)
		}
	default:
		reply = rpc.Error(mcp.UnknownMethod, "Method not found")
	}
	httpserver.WriteJSON(w, 200, reply)
}

func unknownOp(name string) toolResult {
	return toolError("No operation `" + name + "`. Use dify_find to search.")
}

func (catalog mcpCatalog) discover(args map[string]any, version string, limit int) toolResult {
	if raw := args["op"]; raw != nil && raw != "" {
		name, ok := raw.(string)
		if !ok {
			return toolError("`op` must be a string.")
		}
		op, ok := catalog[name]
		if !ok {
			return unknownOp(name)
		}
		return toolJSON(op.describe(name), version, limit, false)
	}
	query, ok := args["query"].(string)
	if _, present := args["query"]; present && !ok {
		return toolError("`query` must be a string.")
	}
	offset := 0
	if value := args["offset"]; value != nil {
		n, ok := value.(json.Number)
		var err error
		offset, err = strconv.Atoi(n.String())
		if !ok || err != nil || offset < 0 {
			return toolError("`offset` must be a whole number, 0 or more.")
		}
	}
	return toolJSON(catalog.find(query, offset), version, limit, false)
}

// Tool calls authenticate once, inside the selected operation. Return OAuth
// challenges as HTTP errors so the client can sign in or request more access.
func (o *OpenAPI) callTool(w http.ResponseWriter, r *http.Request, tool string, args map[string]any, version string) (toolResult, bool) {
	name, _ := args["op"].(string)
	if name == "" {
		return toolError("`op` must be a non-empty string."), true
	}
	fields, ok := args["input"].(map[string]any)
	if !ok {
		return toolError("`input` must be a JSON object."), true
	}
	catalog := o.callableOps(openToken(r))
	op, ok := catalog[name]
	if !ok {
		return unknownOp(name), true
	}
	if tool != "dify_"+op.Effect {
		return toolError("`" + name + "` is a " + op.Effect + " operation. Call it with dify_" + op.Effect + "."), true
	}
	out, refused := o.invokeOperation(r, name, fields)
	if refused != "" {
		return toolError(refused), true
	}
	if out.status == 401 || out.status == 403 && out.header.Get("WWW-Authenticate") != "" {
		for _, header := range []string{"WWW-Authenticate", "Cache-Control"} {
			if value := out.header.Get(header); value != "" {
				w.Header().Set(header, value)
			}
		}
		if out.status == 401 {
			o.unauthorized(w, r)
		} else {
			httpserver.WriteJSON(w, 403, json.RawMessage(out.body.Bytes()))
		}
		return toolResult{}, false
	}
	return catalog.result(out, version, o.Auth.Config.OpenMCPResultLimit), true
}
