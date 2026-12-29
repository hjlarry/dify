package trigger_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/apptest"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type rpcMap = map[string]any

const echoGraph = `{"nodes":[{"id":"s","data":{"type":"start","title":"Start","variables":[{"variable":"name","label":"Name","type":"text-input","required":true}]}},{"id":"e","data":{"type":"end","title":"End","outputs":[{"variable":"echo","value_selector":["s","name"]}]}}],"edges":[{"source":"s","target":"e"}]}`
const askGraph = `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"variable":"name","label":"Name","type":"text-input","required":true}]}},{"id":"a","data":{"type":"answer","answer":"{{#s.name#}}，{{#sys.query#}}"}}],"edges":[{"source":"s","target":"a"}]}`
const initBody = `{"jsonrpc":"2.0","id":"i","method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Desktop","version":"1"}}}`
const listBody = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
const callBody = `{"jsonrpc":"2.0","id":0,"method":"tools/call","params":{"name":"App","arguments":{"name":"<小王>","query":"你好"}}}`

type beforeRead struct {
	io.Reader
	first func()
}

func (s *beforeRead) Read(b []byte) (int, error) {
	if s.first != nil {
		s.first()
		s.first = nil
	}
	return s.Reader.Read(b)
}

type forwardedMCP struct {
	commercial.CommunityPorts
	app   string
	calls int
}

func (e *forwardedMCP) VerifyMCPIdentity(_ context.Context, token, app string) (string, error) {
	e.calls++
	if e.app != app || token != "verified" {
		return "", errors.New("secret detail")
	}
	return "verified@example.test", nil
}

func TestMCPPublication(t *testing.T) {
	h := hooks(t)
	apptest.Register(h.Console, h.engine, h.api.Webhooks.Users)
	pool := h.Storage.PG
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var server, app, path, token string
	var readHook func()
	publish := func(graph string, chat bool) {
		t.Helper()
		app = workflowtest.Request(t, h.Console, graph).Target.App
		if chat {
			pgtest.Exec(t, pool, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", app)
			pgtest.Exec(t, pool, "UPDATE workflows SET type='chat' WHERE app_id=$1", app)
		}
		resp := h.JSON("POST", "apps/"+app+"/server", rpcMap{"parameters": rpcMap{"name": "姓名"}, "description": "Published echo"}, 201)
		server = resp["id"].(string)
		path = "/mcp/server/" + resp["server_code"].(string) + "/mcp"
	}
	call := func(body, v string, status int) rpcMap {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "POST", path, &beforeRead{strings.NewReader(body), readHook})
		readHook = nil
		req.Header.Set("Content-Type", "application/json")
		if v != "" {
			req.Header.Set("MCP-Protocol-Version", v)
		}
		if token != "" {
			req.Header.Set("X-Dify-SSO-Token", token)
		}
		w := httptest.NewRecorder()
		h.Mux.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %d want %d: %s", body, w.Code, status, w.Body.String())
		}
		if status == 202 && w.Body.Len() == 0 {
			return nil
		}
		var doc rpcMap
		if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil {
			t.Fatal(err, w.Body.String())
		}
		return doc
	}
	result := func(body, v string) rpcMap {
		t.Helper()
		d := call(body, v, 200)
		val, ok := d["result"].(rpcMap)
		if !ok || d["jsonrpc"] != "2.0" {
			t.Fatal(body, d)
		}
		return val
	}
	count := func(table string, n int) {
		t.Helper()
		var got int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM "+table+" WHERE app_id=$1", app).Scan(&got); err != nil || got != n {
			t.Fatal(table, n, got, err)
		}
	}
	const latest = "2025-06-18"
	publish(echoGraph, false)
	call(`{}`, "", 422)
	call(`{"jsonrpc":"2.0","method":"unknown"}`, "", 202)
	call(`{"jsonrpc":"2.0","method":"notifications/initialized"}`, "unsupported", 202)
	if d := call(`{"jsonrpc":"2.0","method":"unknown","id":null}`, "", 400); d["error"].(rpcMap)["code"] != float64(-32601) {
		t.Fatal(d)
	}
	if d := call(`{"jsonrpc":"2.0","method":"tools/call","id":2}`, "", 400); d["error"].(rpcMap)["code"] != float64(-32602) {
		t.Fatal(d)
	}
	if d := call(`{"jsonrpc":"2.0","method":"tools/list"}`, "bad", 200); d["id"] != nil || d["error"].(rpcMap)["code"] != float64(-32600) {
		t.Fatal(d)
	}
	if d := call(callBody, "", 200); d["error"].(rpcMap)["message"] != "End user not found" {
		t.Fatal(d)
	}
	count("workflow_runs", 0)
	for range 2 {
		if d := result(initBody, "bad"); d["protocolVersion"] != latest || d["instructions"] != "Published echo" {
			t.Fatal(d)
		}
	}
	if len(result(`{"jsonrpc":"2.0","method":"ping","id":11}`, "")) != 0 {
		t.Fatal("nonempty ping")
	}
	var client string
	if err := pool.QueryRow(ctx, "SELECT name FROM end_users WHERE type='mcp' AND app_id=$1 AND session_id=$2", app, server).Scan(&client); err != nil || client != "Desktop@1" {
		t.Fatal(err, client)
	}
	count("end_users", 2)
	token = "ignored"
	for _, v := range []string{"", latest} {
		info := result(listBody, v)["tools"].([]any)[0].(rpcMap)
		schema := info["inputSchema"].(rpcMap)
		if (info["title"] != nil) != (v == latest) || schema["properties"].(rpcMap)["name"].(rpcMap)["description"] != "姓名" {
			t.Fatal(info)
		}
		got := result(callBody, v)
		if got["isError"] != false || got["content"].([]any)[0].(rpcMap)["text"] != `{"echo": "<小王>"}` || (got["structuredContent"] != nil) != (v == latest) {
			t.Fatal(got)
		}
		if v == latest && got["structuredContent"].(rpcMap)["echo"] != "<小王>" {
			t.Fatal(got)
		}
	}
	count("workflow_runs", 2)
	token = ""
	readHook = func() { h.JSON("POST", "apps/"+app+"/server/refresh", rpcMap{}, 200) }
	if doc := call(callBody, latest, 404); doc["id"] != float64(0) || doc["error"].(rpcMap)["message"] != "Server Not Found" {
		t.Fatal(doc)
	}
	count("workflow_runs", 2)
	publish(askGraph, true)
	result(initBody, "")
	if d := result(callBody, latest); d["structuredContent"].(rpcMap)["answer"] != "<小王>，你好" {
		t.Fatal(d)
	}
	count("messages", 1)
	publish(`{"nodes":[{"id":"a","data":{"type":"trigger-webhook"}},{"id":"e","data":{"type":"end","outputs":[]}}],"edges":[{"source":"a","target":"e"}]}`, false)
	result(initBody, "")
	if d := call(callBody, "", 200); d["error"].(rpcMap)["data"].(rpcMap)["code"] != "trigger_workflow_service_mode_unavailable" {
		t.Fatal(d)
	}
	count("workflow_runs", 0)
	publish(echoGraph, false)
	port := &forwardedMCP{app: app}
	h.Auth.Config.Edition = "ENTERPRISE"
	h.Auth.Enterprise = port
	token = "invalid"
	result(listBody, latest)
	if port.calls != 0 {
		t.Fatal("verified token outside tools/call")
	}
	if d := call(callBody, "", 200); d["error"].(rpcMap)["message"] != "Forwarded identity rejected: forwarded identity verification failed" {
		t.Fatal(d)
	}
	count("workflow_runs", 0)
	count("end_users", 1)
	token = "verified"
	result(callBody, latest)
	count("workflow_runs", 1)
	count("end_users", 2)
	if err := pool.QueryRow(ctx, `SELECT name FROM end_users u JOIN workflow_runs r ON u.app_id=r.app_id AND u.id=r.created_by WHERE u.app_id=$1 AND u.type='mcp'`, app).Scan(&client); err != nil || client != "verified@example.test" || port.calls != 2 {
		t.Fatal(client, err)
	}
}
