package workflow_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

const authGraph = `{"nodes":[
 {"id":"s","data":{"type":"start","variables":[]}},
 {"id":"t","data":{"type":"tool","provider_type":"builtin","provider_id":"demo","tool_name":"lookup","credential_source":"end_user","end_user_auth":{"purpose":"Lookup","allowed_credential_types":["api-key"]},"test_credential_id":"SELECTION","tool_parameters":{},"tool_configurations":{}}},
 {"id":"r","data":{"type":"tool","provider_type":"builtin","provider_id":"demo","tool_name":"detail","credential_source":"reuse_node","reuse_node_id":"t","tool_parameters":{},"tool_configurations":{}}},
 {"id":"e","data":{"type":"end","outputs":[{"variable":"result","value_selector":["r","text"]}]}}
 ],"edges":[{"source":"s","target":"t"},{"source":"t","target":"r"},{"source":"r","target":"e"}]}`

type testTools struct {
	*workflowHTTP
	checks, calls atomic.Int32
	outcome       atomic.Value
	selected      string
}

func newTestTools(t *testing.T) *testTools {
	h := &testTools{}
	h.outcome.Store("valid")
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		type m = engine.Fields
		data, _ := c.Body["data"].(m)
		creds, _ := data["credentials"].(m)
		switch c.Path {
		case "management/tool":
			decl := m{"identity": m{"name": "demo"}, "credentials_schema": []m{{"name": "api_key", "type": "secret-input", "required": true}}, "tools": []m{{"identity": m{"name": "lookup"}}, {"identity": m{"name": "detail"}}}}
			mock.Reply(w, m{"tenant_id": c.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl})
		case "dispatch/tool/validate_credentials":
			if data["result_format"] != "detailed" {
				mock.Send(w, m{"result": true})
				return
			}
			h.checks.Add(1)
			if creds["api_key"] != "selected-secret" || c.Identifier != mock.Identifier {
				t.Error("checked the wrong credential or plugin")
			}
			status := h.outcome.Load().(string)
			var reason any
			if status == "expired" {
				status, reason = "invalid", "credential_expired"
			}
			mock.Send(w, m{"status": status, "reason_code": reason, "retryable": status == "temporarily_unavailable"})
		case "dispatch/tool/invoke":
			h.calls.Add(1)
			if creds["api_key"] != "selected-secret" || c.Identifier != mock.Identifier {
				t.Error("invoked the wrong credential or plugin")
			}
			mock.Send(w, m{"type": "text", "message": m{"text": data["tool"]}})
		default:
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	})
	c, s := workflowtest.Host(t, d.URL, mock.Key)
	h.workflowHTTP = workflowHost(t, c, s, echoGraph)
	add := func(secret string) string {
		return c.JSON("POST", "workspaces/current/tool-provider/builtin/"+mock.Provider+"/add", engine.Fields{"type": "api-key", "credentials": engine.Fields{"api_key": secret}}, 200)["id"].(string)
	}
	add("default-secret")
	h.selected = add("selected-secret")
	return h
}

func TestDraftCredentialPreflight(t *testing.T) {
	h := newTestTools(t)
	path := "apps/" + h.app + "/workflows/draft/test-credentials/preflight"
	test := func(status string) engine.Fields {
		t.Helper()
		result := h.c.JSON("POST", path, nil, 200)
		raw, _ := json.Marshal(result)
		entries := result["credentials"].([]any)
		if len(entries) != 1 || result["ready"] != (status == "connected") || strings.Contains(string(raw), "secret") {
			t.Fatal("readiness or redaction")
		}
		item := entries[0].(engine.Fields)
		nodes := item["node_ids"].([]any)
		if item["node_id"] != "t" || len(nodes) != 2 || nodes[0] != "r" || nodes[1] != "t" || item["status"] != status {
			t.Fatal(item)
		}
		return item
	}
	h.c.JSON("POST", path, nil, 400)
	id := h.draft(echoGraph)
	if r := h.c.JSON("POST", path, nil, 200); r["ready"] != true || len(r["credentials"].([]any)) != 0 {
		t.Fatal(r)
	}
	set := func(raw string) { pgtest.Exec(t, h.c.Storage.PG, "UPDATE workflows SET graph=$1 WHERE id=$2", raw, id) }
	for _, sel := range []string{"null", "\"bad\"", "\"" + uuid.NewString() + "\""} {
		set(strings.ReplaceAll(authGraph, "\"SELECTION\"", sel))
		if item := test("disconnected"); item["check"] != nil || item["credential_id"] != nil {
			t.Fatal(item)
		}
	}
	graph := strings.ReplaceAll(authGraph, "SELECTION", h.selected)
	set(strings.ReplaceAll(graph, `"allowed_credential_types":["api-key"]`, `"allowed_credential_types":["oauth2"],"oauth_client_type":"default"`))
	if item := test("incompatible"); item["credential_id"] != h.selected || item["check"] != nil {
		t.Fatal(item)
	}
	if h.checks.Load() != 0 {
		t.Fatal("provider checked missing selection")
	}
	set(graph)
	for outcome, status := range map[string]string{"valid": "connected", "unsupported": "connected", "expired": "reconnect_required", "invalid": "invalid", "temporarily_unavailable": "temporarily_unavailable", "unrecognized": "temporarily_unavailable"} {
		h.outcome.Store(outcome)
		item := test(status)
		if item["credential_id"] != h.selected || (item["check"] == nil) != (outcome == "unrecognized") {
			t.Fatal(item)
		}
	}
	if h.calls.Load() != 0 || h.checks.Load() != 6 {
		t.Fatal("checks must run once per root, with no invocation")
	}
	var count int
	if err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM workflow_runs WHERE app_id=$1", h.app).Scan(&count); err != nil || count != 0 {
		t.Fatal("preflight created a run", err)
	}
	pgtest.Exec(t, h.c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", h.c.Account)
	h.c.JSON("POST", path, nil, 403)
	if h.checks.Load() != 6 {
		t.Fatal("provider checked before authorization")
	}
}

func TestDraftCredentialExecution(t *testing.T) {
	h := newTestTools(t)
	graph := strings.ReplaceAll(authGraph, "SELECTION", h.selected)
	draft := h.draft(graph)
	path := "apps/" + h.app + "/workflows/draft/"
	inputs := engine.Fields{"inputs": engine.Fields{}}
	h.outcome.Store("invalid")
	for _, suffix := range []string{"run", "nodes/r/run"} {
		result := h.c.JSON("POST", path+suffix, inputs, 400)
		if result["code"] != "test_credentials_not_ready" || result["details"].(engine.Fields)["ready"] != false {
			t.Fatal(result)
		}
	}
	if h.calls.Load() != 0 || h.checks.Load() != 2 {
		t.Fatal("invoked despite invalid credentials")
	}
	h.outcome.Store("valid")
	single := h.c.JSON("POST", path+"nodes/r/run", inputs, 200)
	if single["status"] != "succeeded" || single["outputs"].(engine.Fields)["text"] != "detail" {
		t.Fatal(single)
	}
	frames := h.consoleStream("/workflows/draft/run", inputs)
	end := frames[len(frames)-1]["data"].(engine.Fields)
	if end["status"] != "succeeded" || end["outputs"].(engine.Fields)["result"] != "detail" || h.calls.Load() != 3 || h.checks.Load() != 7 {
		t.Fatal(end, h.calls.Load(), h.checks.Load())
	}
	raw, _ := json.Marshal(frames)
	if strings.Contains(string(raw), "selected-secret") {
		t.Fatal("credential in SSE")
	}
	var saved string
	if err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT graph FROM workflows WHERE id=$1", draft).Scan(&saved); err != nil || saved != graph {
		t.Fatal("draft was rewritten", err)
	}
	// A workflow can reuse an explicitly selected workspace credential too.
	workspace := strings.ReplaceAll(graph, `"credential_source":"end_user","end_user_auth":{"purpose":"Lookup","allowed_credential_types":["api-key"]},"test_credential_id"`, `"credential_id"`)
	pgtest.Exec(t, h.c.Storage.PG, "UPDATE workflows SET graph=$1 WHERE id=$2", workspace, draft)
	single = h.c.JSON("POST", path+"nodes/r/run", inputs, 200)
	if single["status"] != "succeeded" || h.calls.Load() != 4 || h.checks.Load() != 7 {
		t.Fatal(single)
	}
}
func TestDraftCredentialRecheckedByWorker(t *testing.T) {
	h := newTestTools(t)
	graph := strings.ReplaceAll(authGraph, "SELECTION", h.selected)
	h.draft(graph)
	req := workflow.Request{Target: domain.Target{Principal: domain.Principal{Tenant: h.c.Tenant, App: h.app, Role: "account", User: h.c.Account}, Draft: true}, Origin: "debugger", Inputs: engine.Fields{}}
	for _, kind := range []string{"plugin", "role"} {
		h.outcome.Store("valid")
		e, err := h.s.Submit(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if kind == "plugin" {
			h.outcome.Store("expired")
		} else {
			pgtest.Exec(t, h.c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", h.c.Account)
		}
		run := executeJob(t, h.s, e)
		if run.Status != "failed" || h.calls.Load() != 0 {
			t.Fatal(kind, run.Status, h.calls.Load())
		}
	}
	if h.checks.Load() != 3 {
		t.Fatal("unexpected provider checks", h.checks.Load())
	}
}
