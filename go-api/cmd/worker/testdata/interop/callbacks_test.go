package interop

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

type payload = map[string]any

const alertID = "org/alerts:1.0.0@digest"

func callbackDaemon(t *testing.T) *mock.Daemon {
	return mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		switch c.Path {
		case "management/trigger":
			mock.Reply(w, payload{"tenant_id": c.Tenant, "provider": "alerts", "plugin_id": "org/alerts", "plugin_unique_identifier": alertID,
				"declaration": payload{"identity": payload{"name": "alerts", "icon": "icon.svg"}, "events": []payload{{"identity": payload{"name": "incident"}, "parameters": []payload{}}}}})
		case "dispatch/trigger/dispatch_event":
			mock.Send(w, payload{"events": []string{"incident"}, "user_id": "sender", "payload": payload{"id": "ticket-123"}, "response": hex.EncodeToString([]byte("HTTP/1.1 202 Accepted\r\nContent-Type: text/plain\r\n\r\nrecorded"))})
		case "dispatch/trigger/invoke_event":
			d := c.Body["data"].(payload)
			if c.Identifier != alertID || c.Body["user_id"] != "sender" || d["event"] != "incident" || d["payload"].(payload)["id"] != "ticket-123" {
				t.Error("wrong callback scope")
			}
			mock.Send(w, payload{"variables": `{"name":"plugin"}`, "cancelled": false})
		default:
			t.Errorf("unexpected plugin request %s", c.Path)
			http.NotFound(w, r)
		}
	})
}

func submitCallbacks(t *testing.T, c *consoletest.Console, daemon *mock.Daemon) func() {
	t.Helper()
	db := c.Storage.PG
	publish := func(entry string) string {
		t.Helper()
		app := c.JSON("POST", "apps", payload{"name": "callback", "mode": "workflow"}, 201)["id"].(string)
		root := "apps/" + app + "/workflows"
		graph := fmt.Sprintf(`{"nodes":[{"id":"hook","data":%s},{"id":"e","data":{"type":"end","outputs":[{"variable":"value","value_selector":["hook","name"]}]}}],"edges":[{"source":"hook","target":"e"}]}`, entry)
		c.JSON("POST", root+"/draft", payload{"graph": json.RawMessage(graph), "features": payload{}}, 200)
		c.JSON("POST", root+"/publish", payload{}, 200)
		return app
	}
	mcp := publish(`{"type":"start","variables":[{"type":"text-input","variable":"name","required":true}]}`)
	server := c.JSON("POST", "apps/"+mcp+"/server", payload{"description": "local", "parameters": payload{}}, 201)
	path := "/mcp/server/" + server["server_code"].(string) + "/mcp"
	post := func(path, body string, want int) string {
		t.Helper()
		return string(c.Do("POST", path, "application/json", strings.NewReader(body), want))
	}
	init := post(path, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"local","version":"1"}}}`, 200)
	if !strings.Contains(init, `"instructions":"local"`) {
		t.Fatal(init)
	}
	web := publish(`{"type":"trigger-webhook","method":"POST","body":[{"name":"name","type":"string","required":true}],"status_code":202}`)
	hook := c.JSON("GET", "apps/"+web+"/workflows/triggers/webhook?node_id=hook", nil, 200)["webhook_id"].(string)
	post("/triggers/webhook/"+hook, `{"name":"webhook"}`, 202)
	endpoint, sub := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, `INSERT INTO trigger_subscriptions(id,name,tenant_id,user_id,provider_id,endpoint_id,parameters,properties,credentials,credential_type,credential_expires_at,expires_at)
 VALUES($1,'alerts',$2,$3,'org/alerts/alerts',$4,'{}','{}','{}','unauthorized',-1,-1)`, sub, c.Tenant, c.Account, endpoint)
	plugin := publish(fmt.Sprintf(`{"type":"trigger-plugin","provider_id":"org/alerts/alerts","plugin_id":"org/alerts","subscription_id":%q,"event_name":"incident","plugin_unique_identifier":%q,"event_parameters":{}}`, sub, alertID))
	if body := post("/triggers/plugin/"+endpoint, `{"event":"test"}`, 202); body != "recorded" {
		t.Fatal(body)
	}
	calls := func(path string) int {
		n := 0
		for _, call := range daemon.Calls() {
			if call.Path == "dispatch/trigger/"+path && call.Tenant == c.Tenant {
				n++
			}
		}
		return n
	}
	if calls("dispatch_event") != 1 || calls("invoke_event") != 0 {
		t.Fatal("unexpected synchronous invocation")
	}
	return func() {
		t.Helper()
		for app, value := range map[string]string{web: "webhook", plugin: "plugin"} {
			await(t, func() bool {
				var count, ok int
				err := db.QueryRow(t.Context(), `SELECT count(*),count(*) FILTER (WHERE l.status='succeeded' AND r.status='succeeded' AND r.outputs::jsonb->>'value'=$3::text)
        FROM workflow_trigger_logs l LEFT JOIN workflow_runs r ON r.id=l.workflow_run_id AND r.app_id=l.app_id AND r.tenant_id=l.tenant_id
        WHERE l.tenant_id=$1 AND l.app_id=$2`, c.Tenant, app, value).Scan(&count, &ok)
				if err != nil || count > 1 {
					t.Fatal("delivery", value, count, ok, err)
				}
				return ok == 1
			})
		}
		if calls("dispatch_event") != 1 || calls("invoke_event") != 1 {
			t.Fatal("duplicate callback")
		}
		got := post(path, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"callback","arguments":{"name":"after restart"}}}`, 200)
		var rpc struct {
			Result struct{ Content []struct{ Text string } }
		}
		if json.Unmarshal([]byte(got), &rpc) != nil || len(rpc.Result.Content) != 1 || rpc.Result.Content[0].Text != `{"value": "after restart"}` {
			t.Fatal(got)
		}
	}
}
