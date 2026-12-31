package workflow_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type canvasReply struct{ name, args string }
type canvasHost struct {
	*editorHost
	turns chan []canvasReply
}

func newCanvasHost(t *testing.T) *canvasHost {
	h := &canvasHost{editorHost: &editorHost{calls: make(chan engine.Fields, 16)}, turns: make(chan []canvasReply, 16)}
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "management/tools" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if call.Path == "dispatch/llm/invoke" {
			data := call.Body["data"].(engine.Fields)
			if call.Tenant != h.c.Tenant || data["model"] != "test-chat" || data["stream"] != true {
				t.Error("incorrect tenant or model")
			}
			h.calls <- data
			var replies []canvasReply
			select {
			case replies = <-h.turns:
			default:
				t.Error("unplanned invocation")
				http.Error(w, "failed", 500)
				return
			}
			if len(replies) == 0 {
				http.Error(w, "hidden provider detail", 500)
				return
			}
			calls := []any{}
			for _, reply := range replies {
				calls = append(calls, engine.Fields{"id": uuid.NewString(), "type": "function", "function": engine.Fields{"name": reply.name, "arguments": reply.args}})
			}
			data = mock.Delta(0, "", "tool_calls", nil)
			data["delta"].(engine.Fields)["message"].(engine.Fields)["tool_calls"] = calls
			mock.Send(w, data)
			return
		}
		if !mock.Model(w, call) {
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c, s := workflowtest.Host(t, d.URL, mock.Key)
	h.workflowHTTP = workflowHost(t, c, s, echoGraph)
	return h
}

func canvasBody() engine.Fields {
	return engine.Fields{"instruction": "Add a reply", "origin": engine.Fields{"x": 0, "y": 0}, "links": []any{}, "nodes": []any{engine.Fields{"id": "s", "title": "Input", "type": "start", "position": engine.Fields{"x": 1, "y": 2}, "outputs": []string{"q"}}}}
}

func (h *canvasHost) post(body engine.Fields) []engine.Fields {
	h.t.Helper()
	path := "/console/api/apps/" + h.app + "/workflow-fragment"
	raw, _ := json.Marshal(body)
	return h.frames(path, bytes.NewReader(h.c.Do("POST", path, "application/json", bytes.NewReader(raw), 200)))
}

// spec: workflow-point-and-talk/discover-workspace-knowledge-bases-for-retrieval
// spec: workflow-point-and-talk/keep-platform-managed-secrets-outside-model-context
func TestFragmentHTTP(t *testing.T) {
	h := newCanvasHost(t)
	c := h.c
	path := "apps/" + h.app + "/workflow-fragment"
	b := canvasBody()
	c.JSON("POST", "apps/"+uuid.NewString()+"/workflow-fragment", b, 404)
	c.JSON("POST", path, engine.Fields{}, 422)
	b["instruction"] = ""
	c.JSON("POST", path, b, 422)
	b["instruction"] = "Add output"
	if result := c.JSON("POST", path, b, 400); result["code"] != "provider_not_initialize" {
		t.Fatal(result)
	}
	h.configure()
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO datasets(tenant_id,name,created_by,permission,maintainer) VALUES($1,'Visible dataset',$2,'all_team_members',$2),($1,'Private dataset',$2,'only_me',$3),($4,'Foreign dataset',$2,'all_team_members',$2)`, c.Tenant, c.Account, uuid.NewString(), uuid.NewString())
	h.turns <- []canvasReply{{"list_models", "{}"}, {"search_knowledge_bases", "{}"}, {"search_tools", `{"query":"time"}`}, {"search_marketplace", `{"query":"bad?"}`}}
	h.turns <- []canvasReply{{"emit_operation", `{"kind":"llm","id":"m","prompt":"answer"}`}, {"final_result", "{}"}}
	frames := h.post(b)
	last := frames[len(frames)-1]
	if last["event"] != "result" || last["provider"] != mock.Provider || last["model"] != "test-chat" {
		t.Fatal(last)
	}
	if ops := last["plan"].(engine.Fields)["operations"].([]any); len(ops) != 1 {
		t.Fatal(ops)
	}
	first := h.next()
	if tools, ok := first["tools"].([]any); !ok || len(tools) != 19 {
		t.Fatal("missing native tools")
	}
	next := h.next()
	msgs := next["prompt_messages"].([]any)
	raw, _ := json.Marshal(msgs[3:])
	for _, needle := range []string{"Visible dataset", "test-chat", "current_time", "Marketplace disabled"} {
		if !strings.Contains(string(raw), needle) {
			t.Fatalf("missing %s in %.650s", needle, raw)
		}
	}
	for _, secret := range []string{"Private dataset", "Foreign dataset", "synthetic-unit-secret"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("private content in lookup")
		}
	}
}

// spec: workflow-point-and-talk/check-references-at-completion
// spec: workflow-point-and-talk/keep-platform-managed-secrets-outside-model-context
func TestFragmentHTTPPrivateDraft(t *testing.T) {
	h := newCanvasHost(t)
	c := h.c
	pgtest.Exec(t, c.Storage.PG, "UPDATE apps SET mode='advanced-chat' WHERE id=$1", h.app)
	h.configure()
	before := func() string {
		var raw string
		if err := c.Storage.PG.QueryRow(t.Context(), "SELECT graph FROM workflows WHERE app_id=$1", h.app).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	graph := before()
	b := canvasBody()
	b["draft"] = engine.Fields{"nodes": []any{
		engine.Fields{"id": "s", "data": engine.Fields{"type": "start", "title": "Start", "headers": "private-sentinel", "credential_id": "private-key"}},
		engine.Fields{"id": "http", "data": engine.Fields{"type": "http-request", "title": "HTTP", "authorization": engine.Fields{"token": "private-auth"}}},
	}, "links": []any{}, "environment_variables": []any{engine.Fields{"name": "key", "value_type": "string", "value": "private-value"}}}
	h.turns <- []canvasReply{{"inspect_node", `{"node_id":"s","include_config":true}`}, {"inspect_node", `{"node_id":"http","include_config":true}`}, {"list_available_variables", "{}"}, {"read_file", `{"path":"/canvas.json"}`}}
	h.turns <- []canvasReply{{"apply_edits", `{"operations":[{"id":"a","kind":"answer","prompt":"{{#sys.query#}}"},{"kind":"link","id":"s","target":"a"}]}`}, {"final_result", "{}"}}
	frames := h.post(b)
	var preview bool
	for _, event := range frames {
		if plan, ok := event["plan"].(engine.Fields); ok {
			if len(plan["operations"].([]any)) != 0 || plan["changes"] == nil {
				t.Fatal("expected private change set")
			}
			changes := plan["changes"].(engine.Fields)
			if event["event"] == "plan" {
				nodes := changes["nodes"].([]any)
				if len(nodes) != 1 || nodes[0].(engine.Fields)["data"].(engine.Fields)["answer"] != "{{#sys.query#}}" {
					t.Fatal(changes)
				}
				preview = true
			} else if len(changes["nodes"].([]any)) != 0 {
				t.Fatal("replayed an accepted edit")
			}
		}
	}
	if !preview || frames[len(frames)-1]["event"] != "result" {
		t.Fatal(frames[len(frames)-1])
	}
	body, _ := json.Marshal([]any{frames, h.next()["prompt_messages"], h.next()["prompt_messages"]})
	if strings.Contains(string(body), "private-") || !strings.Contains(string(body), "Chatflow: bind source=sys") {
		t.Fatal("incorrect prompt boundary")
	}
	if before() != graph {
		t.Fatal("fragment request persisted the graph")
	}
}

func TestFragmentHTTPAccessAndErrors(t *testing.T) {
	h := newCanvasHost(t)
	c := h.c
	h.configure()
	b := canvasBody()
	path := "apps/" + h.app + "/workflow-fragment"
	other := uuid.NewString()
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Other','workflow',true,true)`, other, uuid.NewString())
	c.JSON("POST", "apps/"+other+"/workflow-fragment", b, 404)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='normal' WHERE account_id=$1", c.Account)
	c.JSON("POST", path, b, 403)
	pgtest.Exec(t, c.Storage.PG, "UPDATE tenant_account_joins SET role='editor' WHERE account_id=$1", c.Account)
	h.turns <- nil
	events := h.post(b)
	if v := events[len(events)-1]; v["event"] != "error" || v["repairable"] != false || v["message"] != "The model invocation failed." {
		t.Fatal(v)
	}
	h.next()
	for range 3 {
		h.turns <- []canvasReply{{"final_result", "{}"}}
	}
	events = h.post(b)
	if v := events[len(events)-1]; v["event"] != "error" || v["repairable"] != true || !strings.Contains(v["message"].(string), "No edits were emitted") {
		t.Fatal(v)
	}
}
