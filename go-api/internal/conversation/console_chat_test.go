package conversation_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) consoleStream(path string, body obj) []obj {
	h.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		h.t.Fatal(err)
	}
	return frames(h.t, h.c.Do("POST", "/console/api/"+path, "application/json", bytes.NewReader(raw), 200))
}

func TestConsoleDirectChat(t *testing.T) {
	calls := make(chan obj, 5)
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path == "dispatch/llm/invoke" {
			calls <- c.Body["data"].(obj)
		}
		return false
	})
	h.credentials()
	path := "apps/" + h.req.App + "/chat-messages"
	h.c.JSON("POST", path, chatBody(), 404)
	pin := h.legacy("chat", "published")
	b := chatBody()
	b["auto_generate_name"] = true
	b["model_config"] = obj{"model": obj{"name": "test-chat", "provider": mock.Provider, "mode": "chat"}}
	h.c.JSON("POST", path, b, 422)
	if len(calls) != 0 {
		t.Fatal("malformed debugger form invoked model")
	}
	b["model_config"] = obj{"model": obj{"name": "test-chat", "provider": mock.Provider, "mode": "chat", "completion_params": obj{}}, "pre_prompt": "private debug", "unrelated": "ignored"}
	got := h.c.JSON("POST", path, b, 200)
	if got["answer"] != "hello world" {
		t.Fatal(got)
	}
	call := <-calls
	if call["stream"] != false || call["prompt_messages"].([]any)[0].(obj)["content"] != "private debug\n" {
		t.Fatal(call["prompt_messages"])
	}
	var exact bool
	if err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT c.from_source='console' AND c.from_account_id=$1 AND c.from_end_user_id IS NULL
 AND c.invoke_from='debugger' AND c.app_model_config_id=$2 AND a.app_model_config_id=$2
 AND m.override_model_configs::jsonb->>'pre_prompt'='private debug'
 AND NOT (m.override_model_configs::jsonb ? 'unrelated') AND m.from_account_id=c.from_account_id
 FROM messages m JOIN conversations c ON c.id=m.conversation_id JOIN apps a ON a.id=c.app_id WHERE m.id=$3`, h.c.Account, pin, got["message_id"]).Scan(&exact); err != nil || !exact {
		t.Fatal(err, exact)
	}
	b["response_mode"] = "streaming"
	b["conversation_id"] = got["conversation_id"]
	b["parent_message_id"] = got["message_id"]
	events := h.consoleStream(path, b)
	if events[len(events)-1]["event"] != "message_end" {
		t.Fatal(events)
	}
	<-calls
	h.json("POST", chatPath, chatBody(), 200)
	if data := <-calls; data["prompt_messages"].([]any)[0].(obj)["content"] != "published\n" {
		t.Fatal(data["prompt_messages"])
	}
}

func (h *host) debugBackend() chan run.AgentRunRequest {
	h.t.Helper()
	requests := make(chan run.AgentRunRequest, 8)
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var req run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				h.t.Error(err)
			}
			requests <- req
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "debug", Status: "running"})
		case "/runs/debug/events/sse":
			agentEvent(w, "debug", "1", "run_started", "", obj{})
			agentEvent(w, "debug", "2", "run_succeeded", "", obj{"output": obj{"text": "done"}, "session_snapshot": obj{"schema_version": 2, "layers": obj{"history": "previous"}}})
		default:
			h.t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	return requests
}

func TestConsoleAgentChat(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.s.Workflows.AgentShellEnabled = true
	requests := h.debugBackend()
	item := h.c.JSON("POST", "agent", obj{"name": "Test Build"}, 201)
	id, app := item["id"].(string), item["app_id"].(string)
	path, alias := "agent/"+id+"/chat-messages", "apps/"+app+"/chat-messages"
	h.exec(`UPDATE agent_config_snapshots SET config_snapshot=$2 WHERE agent_id=$1`, id, agentSoul)
	b := chatBody()
	if got := h.c.JSON("POST", path, b, 403); got["code"] != "agent_preview_unavailable" {
		t.Fatal(got)
	}
	b["draft_type"] = "debug_build"
	h.c.JSON("POST", path, b, 400)
	build := h.c.JSON("POST", "agent/"+id+"/build-draft/checkout", obj{}, 200)
	b["response_mode"] = "blocking"
	h.c.JSON("POST", path, b, 400)
	h.c.JSON("POST", alias, b, 400)
	delete(b, "response_mode")
	b["conversation_id"] = uuid.NewString()
	h.c.JSON("POST", path, b, 404)
	delete(b, "conversation_id")
	submit := func(p, kind string) run.AgentRunRequest {
		t.Helper()
		events := h.consoleStream(p, b)
		if len(events) == 0 || events[len(events)-1]["event"] != "message_end" {
			t.Fatal(events)
		}
		select {
		case req := <-requests:
			c := agentLayer(req, "execution_context")
			cfg := agentLayer(req, "config")
			v, ok := cfg["config_version"].(obj)
			if !ok || cfg["agent_id"] != id || v["id"] != c["agent_config_version_id"] || v["kind"] != kind || v["writable"] != (kind == "build_draft") {
				t.Fatal(cfg, c)
			}
			if c["invoke_from"] != "debugger" || c["agent_config_version_kind"] != kind || c["user_id"] != h.c.Account || c["agent_id"] != id || c["conversation_id"] != events[0]["conversation_id"] {
				t.Fatal(c)
			}
			return req
		default:
			t.Fatal("no execution")
			return run.AgentRunRequest{}
		}
	}
	first := submit(path, "build_draft")
	if first.Metadata["agent_config_snapshot_id"] != build["draft"].(obj)["id"] {
		t.Fatal(first.Metadata)
	}
	b["conversation_id"] = first.Metadata["conversation_id"]
	if got := submit(alias, "build_draft"); got.Snapshot == nil || got.Metadata["conversation_id"] != b["conversation_id"] {
		t.Fatal(got.Metadata)
	}
	h.c.Auth.Config.Edition = "ENTERPRISE"
	h.c.SignIn()
	b["draft_type"] = "draft"
	h.c.JSON("POST", path, b, 404)
	delete(b, "conversation_id")
	preview := submit(path, "draft")
	if preview.Snapshot != nil || preview.Metadata["conversation_id"] == first.Metadata["conversation_id"] {
		t.Fatal(preview.Metadata)
	}
	b["conversation_id"] = preview.Metadata["conversation_id"]
	submit(alias, "draft")
}

func TestConsoleAgentFirstError(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	conversation, v := h.debugAgent(true, finalizableAgent())
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "failure", Status: "running"})
		case "/runs/failure/events/sse":
			agentEvent(w, "failure", "1", "run_failed", "", obj{"reason": "InvokeRateLimitError", "error": "private"})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	b := chatBody()
	b["draft_type"] = "debug_build"
	b["conversation_id"] = conversation
	for _, endpoint := range []string{"chat-messages", "build-chat/finalize"} {
		res := h.c.JSON("POST", "agent/"+v.Agent+"/"+endpoint, b, 429)
		details, ok := res["details"].(obj)
		if res["code"] != "rate_limit_error" || res["message"] == "private" || !ok || details["conversation_id"] != conversation || details["message_id"] == nil || details["task_id"] == nil {
			t.Fatal(res)
		}
		if h.count("go_message_tasks") != 0 {
			t.Fatal("task still active")
		}
	}
}

func finalizableAgent() string {
	return strings.Replace(agentSoul, `"app_variables":[{"name":"name","type":"text","required":true}],`, "", 1)
}

func TestConsoleAgentFinalize(t *testing.T) {
	h := newHost(t, greeting)
	h.credentials()
	h.s.Workflows.AgentShellEnabled = true
	conversation, v := h.debugAgent(true, finalizableAgent())
	path := "agent/" + v.Agent + "/build-chat/finalize"
	h.connectAgent(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/runs":
			var request run.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			c := agentLayer(request, "execution_context")
			prompt, _ := agentLayer(request, "agent_app_user_prompt")["text"].(string)
			if c["conversation_id"] != conversation || c["user_id"] != h.c.Account || c["agent_config_version_id"] != v.Snapshot || c["agent_config_version_kind"] != "build_draft" || !strings.HasPrefix(prompt, "Finalize this Build chat") || !strings.HasSuffix(prompt, "respond FINISHED.") || strings.Contains(prompt, "attacker") {
				t.Error(c, prompt)
			}
			_ = json.NewEncoder(w).Encode(run.AgentRun{ID: "final", Status: "running"})
		case "/runs/final/events/sse":
			agentEvent(w, "final", "1", "run_started", "", obj{})
			b, _ := json.Marshal(obj{"tenant_id": h.c.Tenant, "user_id": h.c.Account, "config_version_id": v.Snapshot, "config_version_kind": "build_draft", "note": "durable change"})
			edit, err := http.NewRequestWithContext(r.Context(), "PUT", h.c.URL+"/inner/api/agent-config/"+v.Agent+"/note", bytes.NewReader(b))
			if err != nil {
				t.Error(err)
				return
			}
			edit.Header.Set("Content-Type", "application/json")
			edit.Header.Set("X-Inner-Api-Key", "test-inner")
			res, err := http.DefaultClient.Do(edit)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = res.Body.Close() }()
			if res.StatusCode != 200 {
				t.Error(res.Status)
			}
			agentEvent(w, "final", "2", "run_succeeded", "", obj{"output": obj{"text": "FINISHED"}, "session_snapshot": obj{"schema_version": 2, "layers": obj{}}})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	})
	if got := h.c.JSON("POST", path, obj{"conversation_id": uuid.NewString(), "draft_type": "draft", "query": "attacker"}, 200); len(got) != 1 || got["result"] != "success" {
		t.Fatal(got)
	}
	var ok bool
	if err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT config_snapshot::jsonb->>'config_note'='durable change' AND NOT EXISTS(
        SELECT 1 FROM agent_config_snapshots WHERE agent_id=$2 AND config_snapshot::jsonb->>'config_note' IS NOT NULL)
        AND EXISTS(SELECT 1 FROM messages WHERE conversation_id=$3 AND answer='FINISHED')
        FROM agent_config_drafts WHERE id=$1`, v.Snapshot, v.Agent, conversation).Scan(&ok); err != nil || !ok || h.count("go_message_tasks") != 0 {
		t.Fatal(ok, err)
	}
}

func TestAdvancedPromptTemplates(t *testing.T) {
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		t.Error("template lookup called plugin", c.Path)
		return false
	})
	const path = "app/prompt-templates?app_mode=chat&model_mode="
	h.c.JSON("GET", path+"chat", nil, 422)
	get := func(q string) obj { return h.c.JSON("GET", path+q+"&model_name=", nil, 200) }
	v := get("chat")
	first := v["chat_prompt_config"].(obj)["prompt"].([]any)[0].(obj)
	if len(v) != 1 || first["role"] != "system" || !strings.HasSuffix(first["text"].(string), "question.\n{{#pre_prompt#}}") {
		t.Fatal(v)
	}
	v = get("completion&has_context=True")
	c := v["completion_prompt_config"].(obj)
	text := c["prompt"].(obj)["text"].(string)
	if !strings.HasPrefix(text, "{{#pre_prompt#}}\nHere are") || !strings.HasSuffix(text, "</histories>\n\n\nHuman: {{#query#}}\n\nAssistant: ") || c["conversation_histories_role"].(obj)["user_prefix"] != "Human" || v["stop"].([]any)[0] != "Human:" {
		t.Fatal(v)
	}
	if len(get("unknown")) != 0 {
		t.Fatal("unsupported model returned a template")
	}
}
