package conversation_test

import (
	"net/http"
	"strings"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

const memoryChat = `{"nodes":[{"id":"s","data":{"title":"Start","type":"start","variables":[]}},{"id":"m","data":{"title":"Model","type":"llm","model":{"provider":"langgenius/demo/demo","name":"test-chat","mode":"chat","completion_params":{}},"prompt_template":[{"role":"system","text":"sys"}],"memory":{"window":{"enabled":true,"size":3},"query_prompt_template":"{{#sys.query#}}"}}},{"id":"a","data":{"title":"Answer","type":"answer","answer":"{{#m.text#}}"}}],"edges":[{"source":"s","target":"m"},{"source":"m","target":"a"}]}`

func TestChatflowModelMemory(t *testing.T) {
	prompts := make(chan string, 8)
	h := pluginHost(t, memoryChat, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "dispatch/llm/invoke" {
			return false
		}
		var parts []string
		for _, msg := range c.Body["data"].(obj)["prompt_messages"].([]any) {
			v := msg.(obj)
			parts = append(parts, v["role"].(string)+"="+v["content"].(string))
		}
		prompts <- strings.Join(parts, "|")
		return false
	})
	h.credentials()
	b := chatBody()
	b["inputs"] = obj{}
	var ids []string
	for i, want := range []string{"user=甲", "user=甲|assistant=hello world|user=乙", "user=甲|assistant=hello world|user=乙|assistant=hello world|user=丙", "user=乙|assistant=hello world|user=丙|assistant=hello world|user=丁"} {
		b["query"] = string([]rune("甲乙丙丁")[i])
		reply := h.json("POST", chatPath, b, 200)
		if reply["answer"] != "hello world" || reply["metadata"].(obj)["usage"].(obj)["total_tokens"] != float64(7) {
			t.Fatal(reply)
		}
		if got := <-prompts; got != "system=sys|"+want {
			t.Fatal(i, got, want)
		}
		ids = append(ids, reply["message_id"].(string))
		b["conversation_id"] = reply["conversation_id"]
	}
	h.exec("UPDATE messages SET parent_message_id=$2 WHERE id=$1", ids[2], ids[0])
	h.exec("UPDATE messages SET parent_message_id=$2 WHERE id=$1", ids[3], ids[2])
	o := run.RunOwner{Tenant: h.req.Tenant, App: h.req.App, User: h.req.User, Role: h.req.Role, Conversation: b["conversation_id"].(string)}
	if history, err := h.s.Workflows.Runs.History(t.Context(), o, ids[3], 500); err != nil || len(history) != 2 || history[0].User != "甲" || history[1].User != "丙" {
		t.Fatal(history, err)
	}
	o.User = ids[0]
	if _, err := h.s.Workflows.Runs.History(t.Context(), o, ids[3], 500); err == nil {
		t.Fatal("cross-user memory")
	}
}
func TestHistoryTokenBudget(t *testing.T) {
	prompts := make(chan []any, 4)
	graph := strings.Replace(memoryChat, `"completion_params":{}`, `"completion_params":{"output_limit":5}`, 1)
	h := pluginHost(t, graph, func(w http.ResponseWriter, c mock.Call) bool {
		switch c.Path {
		case "dispatch/model/schema":
			mock.Send(w, obj{"model_schema": obj{"model": "test-chat", "model_type": "llm", "model_properties": obj{"mode": "chat", "context_size": 9}, "parameter_rules": []obj{{"name": "output_limit", "use_template": "max_tokens"}}}})
			return true
		case "dispatch/llm/num_tokens":
			messages := c.Body["data"].(obj)["prompt_messages"].([]any)
			mock.Send(w, obj{"num_tokens": 1 + 2*len(messages)})
			return true
		case "dispatch/llm/invoke":
			prompts <- c.Body["data"].(obj)["prompt_messages"].([]any)
		}
		return false
	})
	h.credentials()
	b := chatBody()
	b["inputs"] = obj{}
	for _, query := range []string{"甲", "乙", "丙"} {
		b["query"] = query
		r := h.json("POST", chatPath, b, 200)
		b["conversation_id"] = r["conversation_id"]
		if r["answer"] != "hello world" {
			t.Fatal(r)
		}
		got := <-prompts
		if query == "甲" {
			if len(got) != 2 {
				t.Fatal(got)
			}
			continue
		}
		if len(got) != 3 || got[1].(obj)["role"] != "assistant" || got[1].(obj)["content"] != "hello world" || got[2].(obj)["content"] != query {
			t.Fatal(got)
		}
	}
}
func TestMessageCitations(t *testing.T) {
	graph := strings.Replace(memoryChat, `"memory":`, `"context":{"enabled":true,"variable_selector":["conversation","sources"]},"memory":`, 1)
	graph = strings.Replace(graph, `"text":"sys"`, `"text":"{{#context#}}"`, 1)
	h := newHost(t, graph)
	h.credentials()
	h.exec("UPDATE workflows SET conversation_variables=$1 WHERE id=$2", `{"sources":{"id":"context","name":"sources","value_type":"array[object]","value":[{"metadata":{"_source":"knowledge","position":20,"dataset_id":"ds","document_id":"doc","segment_id":"s1","segment_word_count":100,"child_chunks":["internal"]},"content":"正文"},{"metadata":{"_source":"other"},"content":"忽略"},{"metadata":{"_source":"knowledge","dataset_id":"ds","document_id":"doc","segment_id":"s2"},"content":"第二段"}]}}`, h.version)
	b := chatBody()
	b["inputs"] = obj{}
	if m := h.json("POST", chatPath, b, 200)["metadata"].(obj); len(m["retriever_resources"].([]any)) != 0 {
		t.Fatal(m)
	}
	h.exec(`UPDATE workflows SET features='{"retriever_resource":{"enabled":true}}' WHERE id=$1`, h.version)
	b["response_mode"] = "streaming"
	frames := h.stream(chatPath, b)
	end := frames[len(frames)-1]
	check := func(data obj) {
		v := data["retriever_resources"].([]any)
		if len(v) != 2 || v[0].(obj)["content"] != "正文" || v[0].(obj)["position"] != float64(1) || v[0].(obj)["word_count"] != float64(100) || v[1].(obj)["position"] != float64(2) || v[1].(obj)["segment_id"] != "s2" || v[0].(obj)["child_chunks"] != nil {
			t.Fatal(v)
		}
	}
	check(end["metadata"].(obj))
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+end["conversation_id"].(string), nil, 200)
	check(page["data"].([]any)[0].(obj))
}
