package workflow_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

type editorHost struct {
	*workflowHTTP
	calls   chan engine.Fields
	replies chan string
}

func newEditor(t *testing.T) *editorHost { return newEditorResponding(t, nil) }
func newEditorResponding(t *testing.T, respond func(engine.Fields) string) *editorHost {
	h := &editorHost{calls: make(chan engine.Fields, 12), replies: make(chan string, 12)}
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "management/tools" {
			http.Error(w, "unavailable", 503)
			return
		}
		if call.Path == "dispatch/llm/invoke" {
			data := call.Body["data"].(engine.Fields)
			if call.Tenant != h.c.Tenant || data["stream"] != false || data["model"] != "test-chat" {
				t.Errorf("wrong generation scope or mode")
			}
			if respond != nil {
				if reply := respond(data); reply != "" {
					h.calls <- data
					mock.Send(w, mock.Delta(0, reply, "stop", nil))
					return
				}
			}
			select {
			case reply := <-h.replies:
				h.calls <- data
				if reply == "fail" {
					http.Error(w, "private provider diagnostics", 500)
					return
				}
				mock.Send(w, mock.Delta(0, reply, "stop", nil))
			default:
				t.Error("unexpected model invocation")
				http.NotFound(w, r)
			}
			return
		}
		if !mock.Model(w, call) {
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c, s := workflowtest.Host(t, d.URL, mock.Key)
	h.workflowHTTP = workflowHost(t, c, s, `{"nodes":[],"edges":[]}`)
	return h
}

func (h *editorHost) configure() {
	h.c.JSON("POST", "workspaces/current/model-providers/"+mock.Provider+"/credentials", engine.Fields{"credentials": engine.Fields{"api_key": "synthetic-unit-secret", "endpoint": "test"}}, 201)
}

func (h *editorHost) next() engine.Fields {
	h.t.Helper()
	select {
	case data := <-h.calls:
		return data
	default:
		h.t.Fatal("missing generation call")
		return nil
	}
}

func editorBody() engine.Fields {
	return engine.Fields{"instruction": "write {{INPUT_TEXT}}", "model_config": engine.Fields{"provider": mock.Provider, "name": "test-chat", "mode": "chat", "completion_params": engine.Fields{"temperature": 0.25}}}
}

func TestGenerateRule(t *testing.T) {
	h := newEditor(t)
	c := h.c
	const route = "rule-generate"
	body := editorBody()
	c.JSON("POST", route, engine.Fields{}, 422)
	for _, bad := range []any{nil, engine.Fields{"name": "bad"}, false} {
		b := editorBody()
		b["model_config"] = bad
		c.JSON("POST", route, b, 422)
	}
	c.JSON("POST", route, body, 400)
	h.configure()
	h.replies <- "Test {{name}}"
	h.replies <- `["name", "region"]`
	h.replies <- "Hello"
	v := c.JSON("POST", route, body, 200)
	if v["prompt"] != "Test {{name}}" || v["opening_statement"] != "Hello" || v["error"] != "" || len(v["variables"].([]any)) != 2 {
		t.Fatal(v)
	}
	for _, expected := range []string{generation.RulePrompt("write {{INPUT_TEXT}}", false), generation.VariablePrompt("Test {{name}}"), generation.OpenerPrompt("write {{INPUT_TEXT}}", "Test {{name}}")} {
		data := h.next()
		msgs := data["prompt_messages"].([]any)
		if data["model_parameters"].(engine.Fields)["temperature"] != 0.25 || len(msgs) != 1 || msgs[0].(engine.Fields)["role"] != "user" || msgs[0].(engine.Fields)["content"] != expected {
			t.Fatal("incorrect rule stage")
		}
	}
	h.replies <- "prefix"
	h.replies <- "fail"
	h.replies <- "opener"
	v = c.JSON("POST", route, body, 200)
	if v["prompt"] != "prefix" || v["opening_statement"] != "opener" || !strings.Contains(v["error"].(string), "generate variables") || strings.Contains(v["error"].(string), "private") {
		t.Fatal(v)
	}
	h.replies <- "fail"
	if v = c.JSON("POST", route, body, 200); v["prompt"] != "" || v["error"] == "" || len(h.calls) != 4 {
		t.Fatal(v)
	}
	body["no_variable"] = 2
	c.JSON("POST", route, body, 422)
	body["no_variable"] = "yes"
	h.replies <- "node"
	if v = c.JSON("POST", route, body, 200); v["prompt"] != "node" || v["opening_statement"] != "" || len(v["variables"].([]any)) != 0 || len(h.calls) != 5 {
		t.Fatal(v)
	}
}

func TestGenerateCodeAndSchema(t *testing.T) {
	h := newEditor(t)
	h.configure()
	c := h.c
	for k, want := range map[string]string{"prompt": generation.InstructionTemplate, "code": generation.CodeTemplate} {
		if v := c.JSON("POST", "instruction-generate/template", engine.Fields{"type": k}, 200); v["data"] != want {
			t.Fatal(v)
		}
	}
	c.JSON("POST", "instruction-generate/template", engine.Fields{"type": "any"}, 400)
	b := editorBody()
	for _, lang := range []string{"javascript", "python"} {
		if lang != "javascript" {
			b["code_language"] = lang
		}
		h.replies <- "result\n"
		v := c.JSON("POST", "rule-code-generate", b, 200)
		if v["code"] != "result\n" || v["language"] != lang || v["error"] != "" {
			t.Fatal(v)
		}
		if h.next()["prompt_messages"].([]any)[0].(engine.Fields)["content"] != generation.CodePrompt(b["instruction"].(string), lang) {
			t.Fatal("wrong language")
		}
	}
	h.replies <- `{'type': 'object',}`
	v := c.JSON("POST", "rule-structured-output-generate", b, 200)
	if v["output"] != "{\n  \"type\": \"object\"\n}" || v["error"] != "" {
		t.Fatal(v)
	}
	msgs := h.next()["prompt_messages"].([]any)
	if len(msgs) != 2 || msgs[0].(engine.Fields)["role"] != "system" || msgs[1].(engine.Fields)["content"] != b["instruction"] {
		t.Fatal("wrong schema request")
	}
	h.replies <- "null"
	if v = c.JSON("POST", "rule-structured-output-generate", b, 200); v["output"] != "" || v["error"] == "" {
		t.Fatal(v)
	}
}

func TestWorkflowSuggestions(t *testing.T) {
	h := newEditor(t)
	c := h.c
	const path = "workflow-generate/suggestions"
	for _, bad := range []engine.Fields{{}, {"mode": "auto"}, {"mode": "workflow", "count": 0}, {"mode": "workflow", "count": 7}, {"mode": "workflow", "count": 1.2}, {"mode": "advanced-chat", "language": 1}} {
		c.JSON("POST", path, bad, 422)
	}
	b := engine.Fields{"mode": "advanced-chat", "language": "zh-Hans", "count": "2"}
	if got := c.JSON("POST", path, b, 200); len(got["suggestions"].([]any)) != 0 {
		t.Fatal(got)
	}
	h.configure()
	pgtest.Exec(t, c.Storage.PG, `INSERT INTO datasets(tenant_id,name,created_by,permission,maintainer) VALUES($1,'Public data',$2,'all_team_members',$2),($1,'Hidden',$2,'only_me',$3),($4,'Other workspace',$2,'all_team_members',$2)`, c.Tenant, c.Account, uuid.NewString(), uuid.NewString())
	h.replies <- "Ideas:\n[' Straße ', 'STRASSE', 3, '生成周报', 'extra',]"
	v := c.JSON("POST", path, b, 200)
	list := v["suggestions"].([]any)
	if len(list) != 2 || list[0] != "Straße" || list[1] != "生成周报" {
		t.Fatal(v)
	}
	data := h.next()
	msgs := data["prompt_messages"].([]any)
	text := msgs[1].(engine.Fields)["content"].(string)
	if !strings.Contains(text, "Chatflow — conversational multi-turn") || !strings.Contains(text, "Knowledge bases:\n- Public data") || strings.Contains(text, "Hidden") || strings.Contains(text, "Other workspace") || !strings.Contains(text, "time/current_time") || !strings.Contains(text, "Return exactly 2") || !strings.HasSuffix(text, "zh-Hans.") || data["model_parameters"].(engine.Fields)["max_tokens"] != float64(512) {
		t.Fatal(text)
	}
	for _, reply := range []string{"fail", "null", "not an array"} {
		h.replies <- reply
		if got := c.JSON("POST", path, engine.Fields{"mode": "workflow"}, 200); len(got["suggestions"].([]any)) != 0 {
			t.Fatal(got)
		}
		if !strings.Contains(h.next()["prompt_messages"].([]any)[1].(engine.Fields)["content"].(string), "Return exactly 4") {
			t.Fatal("default count")
		}
	}
}
