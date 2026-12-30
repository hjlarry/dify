package transport

import (
	"net/http/httptest"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/mcp"
)

func TestOpenMCPMessages(t *testing.T) {
	for _, test := range []struct {
		body, header, id string
		status, code     int
	}{
		{`[{}]`, "", "", 400, -32600},
		{`null`, "", "", 400, -32700},
		{`{}`, "", "", 202, 0},
		{`{"id":1,"method":"ping"}`, "", "1", 400, -32600},
		{`{"jsonrpc":"2.0","method":"ping","id":true}`, "", "", 400, -32600},
		{`{"jsonrpc":"2.0","method":"ping","id":0}`, "", "0", 200, 0},
		{`{"jsonrpc":"2.0","method":"logging/setLevel","params":{"level":"silent"},"id":1}`, "", "1", 400, -32602},
		{`{"jsonrpc":"2.0","method":"notifications/initialized","id":-42}`, "", "-42", 202, 0},
		{`{"jsonrpc":"2.0","method":"tools/list","params":{"cursor":true},"id":1}`, "", "1", 400, -32602},
		{`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"x","arguments":[]},"id":1}`, "", "1", 400, -32602},
		{`{"jsonrpc":"2.0","method":"ping","id":"x"}`, "future", `"x"`, 400, -32600},
		{`{"jsonrpc":"2.0","method":"ping","id":123456789012345678901234}`, "", "123456789012345678901234", 200, 0},
		{`{"jsonrpc":"2.0","method":"initialize","id":1,"params":{"protocolVersion":"future","capabilities":{},"clientInfo":{"name":"js","version":"1"}}}`, "bad", "1", 200, 0},
		{`{"jsonrpc":"2.0","method":"x","id":1}`, "", "1", 400, -32601},
	} {
		rpc, version, status, out := openMessage([]byte(test.body), test.header)
		if status != test.status || string(rpc.ID) != test.id || test.code == 0 && out != nil || test.code != 0 && out["error"].(map[string]any)["code"] != test.code || status == 200 && version != mcp.Default {
			t.Error(test, rpc, version, status, out)
		}
	}
}
func TestOpenMCPOrigin(t *testing.T) {
	for origin, want := range map[string]bool{"": false, "https://api.test": true, "https://api.test:9000": false, "https://web.test/": true, "null": false, "file://api.test": false, "https://notallowed.test": false} {
		r := httptest.NewRequest("POST", "http://api.test", nil)
		if !openOriginAllowed(r, "") {
			t.Fatal("missing origin")
		}
		r.Header.Set("Origin", origin)
		if openOriginAllowed(r, "*, https://web.test/") != want {
			t.Error(origin)
		}
	}
}
