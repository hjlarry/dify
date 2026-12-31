package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/sse"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const mcpVersion = "2025-11-25"
const mcpBodyLimit = 32 << 20

// Each invocation owns its session. The legacy SSE stream announces a POST
// endpoint and carries replies. Streamable HTTP replies on the POST itself.
type mcpSession struct {
	client        *http.Client
	endpoint      *url.URL
	headers       http.Header
	stream        *sse.Reader
	authRequired  bool
	authChallenge string
}

func (s *mcpSession) request(ctx context.Context, method string, data []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, s.endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return nil, provider.ErrInvalid
	}
	req.Header = s.headers.Clone()
	req.Header.Set("User-Agent", "Dify")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if method == http.MethodGet {
		req.Header.Set("Accept", "text/event-stream")
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodDelete {
		s.authRequired, s.authChallenge = false, ""
	}
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if method != http.MethodDelete {
		s.authRequired = res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden
		s.authChallenge = res.Header.Get("WWW-Authenticate")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		_ = res.Body.Close()
		if res.StatusCode >= 500 && method == http.MethodPost {
			return nil, &engine.NodeError{Type: "ToolInvokeError", Message: "MCP server error", Uncertain: true}
		}
		return nil, toolStatusError(res.StatusCode)
	}
	return res, nil
}

func (s *mcpSession) openStream(ctx context.Context) (io.Closer, error) {
	res, err := s.request(ctx, http.MethodGet, nil)
	if err != nil {
		return nil, err
	}
	media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
	if media == "text/event-stream" {
		scanner := mcpScanner(res.Body)
		data, err := mcpEvent(scanner, "endpoint")
		if err == nil && len(data) > 0 {
			dest, err := s.endpoint.Parse(string(data))
			// Never forward the stored credentials to a different origin.
			if err == nil && dest.User == nil && dest.Scheme == s.endpoint.Scheme && strings.EqualFold(dest.Host, s.endpoint.Host) {
				s.endpoint, s.stream = dest, scanner
				return res.Body, nil
			}
		}
	}
	_ = res.Body.Close()
	return nil, provider.ErrProtocol
}

func (s *mcpSession) connected(ctx context.Context, fn func() (engine.Fields, error)) (engine.Fields, error) {
	suffix := path.Base(s.endpoint.Path)
	if suffix != "mcp" {
		stream, err := s.openStream(ctx)
		var status *engine.NodeError
		if err == nil {
			defer func() { _ = stream.Close() }()
		} else if suffix == "sse" || ctx.Err() != nil || !errors.As(err, &status) && !errors.Is(err, provider.ErrProtocol) {
			return nil, toolRequestError(ctx, err, false)
		}
	}
	init, err := s.rpc(ctx, 1, "initialize", engine.Fields{
		"protocolVersion": mcpVersion, "capabilities": engine.Fields{},
		"clientInfo": engine.Fields{"name": "Dify", "version": "1.21.1"},
	})
	if err != nil {
		return nil, toolRequestError(ctx, err, false)
	}
	if s.headers.Get("Mcp-Session-Id") != "" {
		defer func() {
			finish, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if res, err := s.request(finish, http.MethodDelete, nil); err == nil {
				_ = res.Body.Close()
			}
		}()
	}
	version, _ := init["protocolVersion"].(string)
	switch version {
	case "2024-11-05", "2025-03-26", "2025-06-18", mcpVersion:
		s.headers.Set("MCP-Protocol-Version", version)
	default:
		return nil, provider.ErrProtocol
	}
	if _, err = s.rpc(ctx, 0, "notifications/initialized", nil); err != nil {
		return nil, toolRequestError(ctx, err, false)
	}
	return fn()
}

func (s *mcpSession) call(ctx context.Context, name string, args engine.Fields) (engine.Fields, error) {
	return s.connected(ctx, func() (engine.Fields, error) {
		clean := engine.Fields{}
		for k, v := range args {
			if str, ok := v.(string); v != nil && (!ok || strings.TrimSpace(str) != "") {
				clean[k] = v
			}
		}
		result, err := s.rpc(ctx, 2, "tools/call", engine.Fields{"name": name, "arguments": clean})
		if err != nil {
			var status *engine.NodeError
			if errors.As(err, &status) && !status.Uncertain {
				return nil, status
			}
			return nil, toolRequestError(ctx, err, true)
		}
		return result, nil
	})
}

func (s *mcpSession) rpc(ctx context.Context, id int, method string, params engine.Fields) (engine.Fields, error) {
	message := engine.Fields{"jsonrpc": "2.0", "method": method}
	if params != nil {
		message["params"] = params
	}
	if id != 0 {
		message["id"] = id
	}
	b, err := json.Marshal(message)
	if err != nil {
		return nil, provider.ErrInvalid
	}
	res, err := s.request(ctx, http.MethodPost, b)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if id == 0 {
		return nil, nil
	}
	if id == 1 && s.stream == nil {
		if v := res.Header.Get("Mcp-Session-Id"); v != "" {
			if len(v) > 1024 || strings.IndexFunc(v, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
				return nil, provider.ErrProtocol
			}
			s.headers.Set("Mcp-Session-Id", v)
		}
	}
	stream := s.stream
	if stream == nil {
		media, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		switch media {
		case "text/event-stream":
			stream = mcpScanner(res.Body)
		case "application/json":
		default:
			return nil, provider.ErrProtocol
		}
	} else {
		_ = res.Body.Close()
	}
	for {
		var data []byte
		if stream == nil {
			data, err = io.ReadAll(io.LimitReader(res.Body, mcpBodyLimit+1))
		} else {
			data, err = mcpEvent(stream, "message")
		}
		if err != nil || len(data) > mcpBodyLimit {
			return nil, provider.ErrProtocol
		}
		var reply struct {
			JSONRPC, Method string
			ID              json.RawMessage
			Result          engine.Fields
			Error           engine.Fields
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if !json.Valid(data) || dec.Decode(&reply) != nil || reply.JSONRPC != "2.0" {
			return nil, provider.ErrProtocol
		}
		if stream != nil && reply.Method != "" && len(reply.ID) == 0 {
			continue
		}
		if string(reply.ID) != strconv.Itoa(id) {
			return nil, provider.ErrProtocol
		}
		if reply.Error != nil {
			return nil, &engine.NodeError{Type: "ToolInvokeError", Message: "MCP server returned an RPC error"}
		}
		if reply.Result == nil {
			return nil, provider.ErrProtocol
		}
		return reply.Result, nil
	}
}

func mcpScanner(r io.Reader) *sse.Reader {
	return sse.NewReader(io.LimitReader(r, mcpBodyLimit+1), mcpBodyLimit)
}
func mcpEvent(reader *sse.Reader, want string) ([]byte, error) {
	for {
		f, err := reader.Next()
		if err != nil {
			return nil, provider.ErrProtocol
		}
		if f.Event == want || f.Event == "" && want == "message" {
			return f.Data, nil
		}
	}
}

// list runs tools/list on the negotiated session and follows cursors in
// order. Reject partial catalogs so that a malformed page cannot erase a
// previously working set of tools.
func (s *mcpSession) list(ctx context.Context) ([]provider.Object, error) {
	tools := []provider.Object{}
	seen := map[string]bool{}
	pages := map[string]bool{}
	_, err := s.connected(ctx, func() (engine.Fields, error) {
		params := engine.Fields{}
		remaining := mcpBodyLimit
		for page := 0; page < 100; page++ {
			result, err := s.rpc(ctx, page+2, "tools/list", params)
			if err != nil {
				return nil, err
			}
			encoded, err := json.Marshal(result)
			if err != nil || len(encoded) > remaining {
				return nil, provider.ErrProtocol
			}
			remaining -= len(encoded)
			entries, ok := result["tools"].([]any)
			if !ok {
				return nil, provider.ErrProtocol
			}
			for _, raw := range entries {
				item, _ := raw.(engine.Fields)
				name, _ := item["name"].(string)
				schema, _ := item["inputSchema"].(engine.Fields)
				if name == "" || seen[name] || schema["type"] != "object" {
					return nil, provider.ErrProtocol
				}
				seen[name] = true
				if item["description"] == nil {
					item["description"] = ""
				}
				tools = append(tools, item)
			}
			if result["nextCursor"] == nil || result["nextCursor"] == "" {
				return nil, nil
			}
			cursor, ok := result["nextCursor"].(string)
			if !ok || pages[cursor] {
				return nil, provider.ErrProtocol
			}
			pages[cursor] = true
			params["cursor"] = cursor
		}
		return nil, provider.ErrProtocol
	})
	if err != nil {
		return nil, err
	}
	return tools, nil
}
