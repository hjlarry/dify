package adapter

import (
	"bufio"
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

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

const mcpVersion = "2025-11-25"
const mcpBodyLimit = 32 << 20

// Each invocation owns its session. The legacy SSE stream announces a POST
// endpoint and carries replies. Streamable HTTP replies on the POST itself.
type mcpSession struct {
	client   *http.Client
	endpoint *url.URL
	headers  http.Header
	stream   *bufio.Scanner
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
	res, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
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
	res.Body.Close()
	return nil, provider.ErrProtocol
}

func (s *mcpSession) call(ctx context.Context, name string, args engine.Fields) (engine.Fields, error) {
	suffix := path.Base(s.endpoint.Path)
	if suffix != "mcp" {
		stream, err := s.openStream(ctx)
		var status *engine.NodeError
		if err == nil {
			defer stream.Close()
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
				res.Body.Close()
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
	defer res.Body.Close()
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
		res.Body.Close()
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

func mcpScanner(r io.Reader) *bufio.Scanner {
	s := bufio.NewScanner(io.LimitReader(r, mcpBodyLimit+1))
	s.Buffer(make([]byte, 4096), mcpBodyLimit)
	return s
}

func mcpEvent(s *bufio.Scanner, want string) ([]byte, error) {
	kind := "message"
	var data bytes.Buffer
	for s.Scan() {
		line := s.Text()
		if line == "" {
			if data.Len() > 0 && kind == want {
				return data.Bytes(), nil
			}
			data.Reset()
			kind = "message"
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "event":
			kind = value
		case "data":
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(value)
		}
	}
	return nil, provider.ErrProtocol
}
