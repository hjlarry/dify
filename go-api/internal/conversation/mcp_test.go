package conversation_test

import (
	"net/http"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/apptest"
	"github.com/langgenius/dify/go-api/internal/identity"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestLegacyMCPInvocation(t *testing.T) {
	for _, agent := range []bool{false, true} {
		h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
			if c.Path == "management/tool" {
				lookupDeclaration(w)
				return true
			}
			return false
		})
		if agent {
			h.classic("function_call")
		} else {
			h.legacy("chat", "你好 {{name}}")
			h.credentials()
		}
		c := h.c
		_, tokens := identity.Register(nil, c.Auth.Config, c.Storage, c.Auth.SaaS, c.Auth.Enterprise)
		apptest.Register(c, h.s.Workflows, tokens.Store)
		app := h.req.App
		d := c.JSON("POST", "apps/"+app+"/server", obj{"parameters": obj{"name": "称呼"}}, 201)
		path := "/mcp/server/" + d["server_code"].(string) + "/mcp"
		call := func(method string, params obj) obj {
			t.Helper()
			resp := h.json("POST", path, obj{"jsonrpc": "2.0", "method": method, "id": "key", "params": params}, 200)
			val, ok := resp["result"].(obj)
			if !ok || resp["id"] != "key" {
				t.Fatal(method, resp)
			}
			return val
		}
		call("initialize", obj{"protocolVersion": "2025-03-26", "clientInfo": obj{"name": "fixture", "version": "1"}, "capabilities": obj{}})
		tool := call("tools/list", nil)["tools"].([]any)[0].(obj)
		schema := tool["inputSchema"].(obj)
		if schema["properties"].(obj)["name"].(obj)["description"] != "称呼" || len(schema["required"].([]any)) != 2 {
			t.Fatal(schema)
		}
		answer := call("tools/call", obj{"name": tool["name"], "arguments": obj{"name": "小王", "query": "你好"}})
		if answer["content"].([]any)[0].(obj)["text"] != "hello world" || answer["structuredContent"] != nil {
			t.Fatal(answer)
		}
		var n int
		err := c.Storage.PG.QueryRow(t.Context(), `SELECT count(*) FROM messages m JOIN end_users e ON m.from_end_user_id=e.id AND m.app_id=e.app_id WHERE m.app_id=$1 AND e.type='mcp' AND e.session_id=$2 AND m.answer='hello world' AND m.query='你好'`, app, d["id"]).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal(n, err)
		}
	}
}
