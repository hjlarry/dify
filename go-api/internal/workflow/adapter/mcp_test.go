package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func mcpReply(status int, media, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {media}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestMCPClient(t *testing.T) {
	const init = `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`
	const result = `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"hi"}],"_meta":{"details":[{"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}}]}}}`
	for _, mode := range []string{"mcp", "sse", "fallback"} {
		t.Run(mode, func(t *testing.T) {
			url, _ := url.Parse("https://example.org/" + mode)
			client := &http.Client{}
			s := mcpSession{client: client, endpoint: url, headers: http.Header{"Authorization": {"Bearer mock"}}}
			var methods []string
			client.Transport = toolTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer mock" || r.Host != "example.org" {
					t.Fatal("credentials or origin")
				}
				if r.Method == "GET" {
					if mode == "fallback" {
						return mcpReply(405, "", ""), nil
					}
					if mode != "sse" {
						t.Fatal("unexpected SSE")
					}
					return mcpReply(200, "text/event-stream", ": ok\r\n\r\nevent: endpoint\r\ndata: /messages?session=1\r\n\r\nevent: message\ndata: "+init+"\n\ndata: "+result+"\n\n"), nil
				}
				if mode == "sse" && r.URL.RequestURI() != "/messages?session=1" {
					t.Fatal("wrong SSE endpoint")
				}
				if len(methods) > 0 && (r.Header.Get("MCP-Protocol-Version") != "2025-06-18" || mode != "sse" && r.Header.Get("Mcp-Session-Id") != "abc") {
					t.Fatal("lost session")
				}
				if r.Method == "DELETE" {
					methods = append(methods, "DELETE")
					return mcpReply(204, "", ""), nil
				}
				var msg struct {
					Method string
					Params engine.Fields
					ID     *int
				}
				if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&msg) != nil {
					t.Fatal("invalid request")
				}
				methods = append(methods, msg.Method)
				switch msg.Method {
				case "initialize":
					if msg.ID == nil || *msg.ID != 1 || msg.Params["protocolVersion"] != mcpVersion {
						t.Fatal("bad initialize")
					}
					if mode != "sse" {
						res := mcpReply(200, "application/json", init)
						res.Header.Set("Mcp-Session-Id", "abc")
						return res, nil
					}
				case "notifications/initialized":
					if msg.ID != nil {
						t.Fatal("notification with id")
					}
				case "tools/call":
					if msg.ID == nil || *msg.ID != 2 || msg.Params["name"] != "fetch" || !reflect.DeepEqual(msg.Params["arguments"], engine.Fields{"flags": []any{"a"}, "keep": false, "n": float64(0)}) {
						t.Fatal("argument conversion", msg)
					}
					if mode != "sse" {
						return mcpReply(200, "text/event-stream; charset=utf-8", ": keepalive\n\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nevent: message\ndata: "+strings.Replace(result, ",", ",\ndata: ", 1)+"\n\n"), nil
					}
				default:
					t.Fatal(msg.Method)
				}
				return mcpReply(202, "", ""), nil
			})
			reply, err := s.call(t.Context(), "fetch", engine.Fields{"n": 0, "keep": false, "flags": []any{"a"}, "missing": nil, "blank": " \t"})
			if err != nil || mcpUsage(reply["_meta"], 0) != (engine.Usage{Prompt: 7, Completion: 2, Total: 9}) {
				t.Fatal(reply, err)
			}
			want := "initialize notifications/initialized tools/call"
			if mode != "sse" {
				want += " DELETE"
			}
			if strings.Join(methods, " ") != want {
				t.Fatal(methods)
			}
		})
	}
}

func TestMCPBoundary(t *testing.T) {
	for _, dest := range []string{"https://other.example/path", "//other.example", "http://example.org/path", "https://name@example.org/"} {
		u, _ := url.Parse("https://example.org/sse")
		s := mcpSession{client: &http.Client{Transport: toolTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" {
				t.Fatal("forwarded session to untrusted endpoint")
			}
			return mcpReply(200, "text/event-stream", "event: endpoint\ndata: "+dest+"\n\n"), nil
		})}, endpoint: u, headers: http.Header{}}
		if _, err := s.call(t.Context(), "run", nil); err == nil {
			t.Fatal(dest)
		}
	}
	u, _ := url.Parse("https://example.org/mcp?hidden=redact")
	for _, bad := range []string{"", `{"id":3,"jsonrpc":"2.0","result":{}}`, "broken"} {
		n := 0
		s := mcpSession{endpoint: u, headers: http.Header{}, client: &http.Client{Transport: toolTransport(func(r *http.Request) (*http.Response, error) {
			n++
			switch n {
			case 1:
				return mcpReply(200, "application/json", `{"id":1,"jsonrpc":"2.0","result":{"protocolVersion":"2024-11-05"}}`), nil
			case 2:
				return mcpReply(202, "", ""), nil
			default:
				if bad == "" {
					return nil, errors.New("redact")
				}
				return mcpReply(200, "application/json", bad), nil
			}
		})}}
		_, err := s.call(t.Context(), "run", nil)
		var e *engine.NodeError
		if n != 3 || !errors.As(err, &e) || !e.Uncertain || strings.Contains(err.Error(), "redact") {
			t.Fatal(n, err)
		}
	}
}

func TestMCPContent(t *testing.T) {
	binding, structured, err := mcpParameters(`[{"name":"fetch","inputSchema":{"type":"object","properties":{"q":{"type":"string"},"limit":{"type":["integer","null"]},"flags":{"anyOf":[{"type":"string"},{"type":"array"}]}},"required":["q"]},"outputSchema":{"type":"object"}}]`, "fetch")
	raw, errSchema := json.Marshal(binding.Declaration)
	if errSchema != nil || !strings.Contains(string(raw), `"anyOf":[{"type":"string"},{"type":"array"}]`) || !strings.Contains(string(raw), `"type":["integer","null"]`) {
		t.Fatal(string(raw), errSchema)
	}
	params := binding.Parameters
	if err != nil || !structured || params["limit"].Type != "number" || !params["q"].Required || params["flags"].Type != "" {
		t.Fatal(params, err)
	}
	var reply engine.Fields
	if err := json.Unmarshal([]byte(`{"content":[{"type":"text","text":"[{\"a\":1},{\"b\":2}]"},{"type":"text","text":"[\"a\",true]"},{"type":"text","text":" {bad} "},{"type":"resource","resource":{"text":"{}"}},{"type":"resource","resource":{"blob":"YQ=="}},{"type":"image","data":"Yg==","mimeType":"image/png"},{"type":"audio","data":"Yw==","mimeType":"audio/mpeg"}],"structuredContent":{"items":[3]}}`), &reply); err != nil {
		t.Fatal(err)
	}
	for _, typed := range []bool{false, true} {
		var got []provider.ToolMessage
		err := emitMCP(reply, typed, func(m provider.ToolMessage) error { got = append(got, m); return nil })
		if err != nil || len(got) != 9 || got[0].Type != "json" || got[1].Type != "json" || got[2].Message["text"] != "['a', True]" || got[3].Message["text"] != " {bad} " || got[4].Message["text"] != "{}" || got[5].Meta["mime_type"] != "application/octet-stream" || string(got[6].Message["blob"].([]byte)) != "b" || got[7].Meta["mime_type"] != "audio/mpeg" || (got[8].Message["variable_name"] == "items") != typed || (got[8].Type == "json") == typed {
			t.Fatal(got, err)
		}
	}
}

func TestMCPDiscovery(t *testing.T) {
	for _, mode := range []string{"ok", "repeat", "duplicate", "missing", "denied"} {
		t.Run(mode, func(t *testing.T) {
			endpoint, _ := url.Parse("https://catalog.example.net/mcp")
			var finished, accepted bool
			client := &http.Client{Transport: toolTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method == "DELETE" {
					finished = true
					return mcpReply(204, "", ""), nil
				}
				var req struct {
					Method string
					ID     int
					Params engine.Fields
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Fatal(err)
				}
				if req.Method == "initialize" {
					if mode == "denied" {
						res := mcpReply(401, "", "")
						res.Header.Set("WWW-Authenticate", "Bearer")
						return res, nil
					}
					res := mcpReply(200, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18","capabilities":{}}}`)
					res.Header.Set("Mcp-Session-Id", "test-session")
					return res, nil
				}
				if r.Header.Get("Mcp-Session-Id") != "test-session" {
					t.Error("session lost")
				}
				if req.Method == "notifications/initialized" {
					accepted = true
					return mcpReply(202, "", ""), nil
				}
				if !accepted || req.Method != "tools/list" {
					t.Fatal("invalid initialization")
				}
				if req.ID == 2 {
					if mode == "missing" {
						return mcpReply(200, "application/json", `{"jsonrpc":"2.0","id":2,"result":{}}`), nil
					}
					return mcpReply(200, "application/json", `{"jsonrpc":"2.0","id":2,"result":{"tools":[{"name":"first","inputSchema":{"type":"object"}}],"nextCursor":"two"}}`), nil
				}
				if req.Params["cursor"] != "two" || req.ID != 3 {
					t.Error("missing second page")
				}
				name := "second"
				if mode == "duplicate" {
					name = "first"
				}
				next := ""
				if mode == "repeat" {
					next = `,"nextCursor":"two"`
				}
				return mcpReply(200, "application/json", `{"jsonrpc":"2.0","id":3,"result":{"tools":[{"name":"`+name+`","inputSchema":{"type":"object"}}]`+next+`}}`), nil
			})}
			session := mcpSession{client: client, endpoint: endpoint, headers: http.Header{}}
			data, err := session.list(t.Context())
			if mode == "denied" {
				if err == nil || session.authChallenge != "Bearer" {
					t.Fatal("unauthorized server did not challenge")
				}
			} else if !finished {
				t.Error("session not closed")
			}
			if mode != "ok" {
				if err == nil || data != nil {
					t.Fatal("failed discovery leaked partial results")
				}
			} else if err != nil || len(data) != 2 || data[0]["description"] != "" || data[1]["name"] != "second" {
				t.Fatal(data, err)
			}
		})
	}
}

type mcpTestVault struct{ provider.Vault }

func (mcpTestVault) Decrypt(ctx context.Context, tenant, raw string, keys []string) (provider.Credentials, error) {
	return provider.ParseCredentials(raw)
}

func TestMCPAuthorizationRetry(t *testing.T) {
	u, _ := url.Parse("https://example.org/mcp")
	for _, mode := range []string{"renew", "denied", "ambiguous", "identity", "redirect", "network"} {
		t.Run(mode, func(t *testing.T) {
			grants, calls := 0, 0
			row := provider.MCPTool{ID: "tools", URL: u.String(), Mode: "off", Authed: true}
			if mode == "identity" {
				row.Mode = "idp_token"
			}
			bindings := ToolProviders{Vault: mcpTestVault{}, RenewMCP: func(ctx context.Context, tenant string, used provider.MCPTool, challenge string) (provider.MCPTool, error) {
				grants++
				if used.ID != "tools" || challenge != "Bearer" {
					t.Error("invalid retry")
				}
				used.Credentials = `{"access_token":"replacement"}`
				if mode == "redirect" {
					used.URL = "https://changed.example/mcp"
				}
				return used, nil
			}}
			client := &http.Client{Transport: toolTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "example.org" {
					t.Fatal("changed destination")
				}
				var msg struct{ Method string }
				if json.NewDecoder(r.Body).Decode(&msg) != nil {
					t.Fatal("request")
				}
				switch msg.Method {
				case "initialize":
					return mcpReply(200, "application/json", `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`), nil
				case "notifications/initialized":
					return mcpReply(202, "", ""), nil
				case "tools/call":
					calls++
					if mode == "network" {
						return nil, errors.New("connection closed")
					}
					if mode == "ambiguous" {
						return mcpReply(502, "", ""), nil
					}
					if calls == 1 || mode == "denied" {
						res := mcpReply(401, "", "")
						res.Header.Set("WWW-Authenticate", "Bearer")
						return res, nil
					}
					if r.Header.Get("Authorization") != "Bearer replacement" {
						t.Fatal("missing new token")
					}
					return mcpReply(200, "application/json", `{"jsonrpc":"2.0","id":2,"result":{"content":[]}}`), nil
				}
				t.Fatal("unknown operation")
				return nil, nil
			})}
			_, err := bindings.callMCP(t.Context(), client, row, u, http.Header{}, "read", nil)
			if (err == nil) != (mode == "renew") {
				t.Fatal("unexpected outcome", err)
			}
			switch mode {
			case "network", "ambiguous", "identity":
				if calls != 1 || grants != 0 {
					t.Fatal("unsafe replay", calls, grants)
				}
			case "redirect":
				if calls != 1 || grants != 1 {
					t.Fatal("stale URL", calls, grants)
				}
			default:
				if calls != 2 || grants != 1 {
					t.Fatal("retry count", calls, grants)
				}
			}
		})
	}
}
