package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/httpserver"
	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

const opaqueLimit = 64 << 10

func (a API) mcpRequest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, err := a.Service.Apps.ResolveMCP(ctx, r.PathValue("server_code"))
	if errors.Is(err, domain.ErrServerMissing) {
		var raw []byte
		if r.ContentLength <= opaqueLimit {
			if b, err := io.ReadAll(io.LimitReader(r.Body, opaqueLimit+1)); err == nil {
				raw = b
			}
		}
		serverMissing(w, raw)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bodyLimit))
	if err != nil || !utf8.Valid(raw) || !json.Valid(raw) {
		httpserver.WriteError(w, 400, "bad_request", "Invalid JSON payload.")
		return
	}
	req, ok := rpcPayload(w, raw)
	if !ok {
		return
	}
	if invalid := req.Check(); invalid != nil {
		if req.ID == nil {
			w.WriteHeader(202)
			return
		}
		httpserver.WriteJSON(w, 400, invalid)
		return
	}
	version := r.Header.Get("MCP-Protocol-Version")
	if version == "" || req.Method == "initialize" || req.Notification() {
		version = mcp.Default
	} else if !mcp.SupportedProtocol(version) {
		httpserver.WriteJSON(w, 200, req.Error(mcp.InvalidRequest, "Unsupported MCP-Protocol-Version: "+version))
		return
	}
	p, err := a.Service.Apps.MCPPublication(ctx, id)
	if errors.Is(err, domain.ErrServerMissing) {
		serverMissing(w, raw)
		return
	}
	if err != nil {
		fail(w, err)
		return
	}
	if req.Notification() {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(202)
		return
	}
	if len(req.ID) == 0 || string(req.ID) == "null" {
		httpserver.WriteJSON(w, 400, req.Error(mcp.InvalidRequest, "Request ID is required"))
		return
	}
	httpserver.WriteJSON(w, 200, a.Service.HandleMCP(ctx, a.MCP, p, req, version, r.Header.Get("X-Dify-SSO-Token")))
}

func rpcPayload(w http.ResponseWriter, b []byte) (mcp.Request, bool) {
	var fields map[string]json.RawMessage
	var req mcp.Request
	invalid := func() (mcp.Request, bool) {
		httpserver.WriteError(w, 422, "unprocessable_entity", "Invalid MCP request payload.")
		return mcp.Request{}, false
	}
	if json.Unmarshal(b, &fields) != nil {
		return invalid()
	}
	var missing []string
	for _, k := range []string{"jsonrpc", "method"} {
		if _, ok := fields[k]; !ok {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		httpserver.MissingFields(w, missing...)
		return req, false
	}
	if fields["jsonrpc"][0] != '"' || fields["method"][0] != '"' {
		return invalid()
	}
	_ = json.Unmarshal(fields["jsonrpc"], &req.JSONRPC)
	_ = json.Unmarshal(fields["method"], &req.Method)
	if raw := fields["params"]; len(raw) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&req.Params) != nil {
			return invalid()
		}
	}
	req.ID = fields["id"]
	if len(req.ID) > 0 && string(req.ID) != "null" && parseRPCID(req.ID) == nil {
		return invalid()
	}
	return req, true
}

// Unknown servers have a bounded, byte-stable response even for malformed
// bodies. Only the request id is echoed. Keep number lexemes exact.
func serverMissing(w http.ResponseWriter, raw []byte) {
	var id any
	if len(raw) <= opaqueLimit && utf8.Valid(raw) && boundedDepth(raw) {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil {
			id = parseRPCID(fields["id"])
		}
	}
	httpserver.WriteAccessJSON(w, 404, domain.View{"error": domain.View{"code": mcp.InvalidRequest, "message": "Server Not Found"}, "id": id, "jsonrpc": "2.0"})
}

func boundedDepth(b []byte) bool {
	depth := 0
	quoted := false
	for i := 0; i < len(b); i++ {
		if quoted && b[i] == '\\' {
			i++
			continue
		}
		if b[i] == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		switch b[i] {
		case '{', '[':
			depth++
			if depth > 64 {
				return false
			}
		case '}', ']':
			depth--
		}
	}
	return true
}

// raw is a validated JSON value. encoding/json silently replaces unpaired
// UTF-16 escapes with U+FFFD, which would echo a different request id.
func parseRPCID(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	if raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9' {
		return raw
	}
	if raw[0] != '"' {
		return nil
	}
	for i := 1; i < len(raw)-1; i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' {
			continue
		}
		v, _ := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		i += 4
		if v < 0xd800 || v > 0xdfff {
			continue
		}
		if v >= 0xdc00 || i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return nil
		}
		low, _ := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if low < 0xdc00 || low > 0xdfff {
			return nil
		}
		i += 6
	}
	var id string
	if json.Unmarshal(raw, &id) != nil {
		return nil
	}
	return id
}
