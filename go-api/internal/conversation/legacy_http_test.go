package conversation_test

import (
	"net/http"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const completionPath = "/v1/completion-messages"

func TestLegacyChatStreamParity(t *testing.T) {
	requests := make(chan obj, 4)
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path == "dispatch/llm/invoke" {
			requests <- c.Body["data"].(obj)
		}
		return false
	})
	h.legacy("chat", "你好 {{name}}")
	b := chatBody()
	if v := h.json("POST", chatPath, b, 400); v["code"] != "provider_not_initialize" {
		t.Fatal(v)
	}
	h.credentials()
	h.json("POST", completionPath, b, 400)
	h.json("POST", chatPath, obj{"user": "visitor", "inputs": obj{}, "query": "required"}, 400)
	if h.count("messages") != 0 {
		t.Fatal("invalid request created message")
	}
	first := h.json("POST", chatPath, b, 200)
	if first["event"] != "message" || first["mode"] != "chat" || first["id"] != first["message_id"] || first["answer"] != "hello world" || first["metadata"].(obj)["usage"].(obj)["total_tokens"] != float64(7) {
		t.Fatal(first)
	}
	request := <-requests
	msgs := request["prompt_messages"].([]any)
	if request["stream"] != false || request["stop"] != nil || len(msgs) != 2 || msgs[0].(obj)["content"] != "你好 小王\n" || msgs[1].(obj)["content"] != "你好" {
		t.Fatal(msgs)
	}
	h.legacy("chat", "新版本")
	b["conversation_id"], b["query"], b["response_mode"] = first["conversation_id"], "下一轮", "streaming"
	events := h.stream(chatPath, b)
	if len(events) != 3 {
		t.Fatal(events)
	}
	for i, item := range events {
		if item["task_id"] != events[0]["task_id"] || item["id"] != item["message_id"] || item["id"] != events[0]["id"] || item["id"] == first["id"] || item["conversation_id"] != first["conversation_id"] || item["created_at"] == nil || item["workflow_run_id"] != nil {
			t.Fatal(item)
		}
		if i < 2 && (item["event"] != "message" || len(item["from_variable_selector"].([]any)) != 0) {
			t.Fatal(item)
		}
	}
	if events[0]["answer"] != "hello" || events[1]["answer"] != " world" || events[2]["event"] != "message_end" || events[2]["metadata"].(obj)["usage"].(obj)["prompt_tokens"] != float64(5) {
		t.Fatal(events)
	}
	request = <-requests
	msgs = request["prompt_messages"].([]any)
	if request["stream"] != true || len(msgs) != 4 || msgs[0].(obj)["content"] != "你好 小王\n" || msgs[1].(obj)["content"] != "你好" || msgs[2].(obj)["role"] != "assistant" || msgs[2].(obj)["content"] != "hello world" || msgs[3].(obj)["content"] != "下一轮" {
		t.Fatal(msgs)
	}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+first["conversation_id"].(string), nil, 200)
	if v := page["data"].([]any); len(v) != 2 || v[1].(obj)["answer"] != "hello world" {
		t.Fatal(v)
	}
	if h.count("workflow_runs") != 0 || h.count("go_message_tasks") != 0 {
		t.Fatal("unexpected execution state")
	}
	var ok bool
	err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT bool_and(message_tokens=5 AND answer_tokens=2 AND status='normal' AND model_id='test-chat' AND message->0->>'role'='system' AND message::text NOT LIKE '%fixture-test-key%') FROM messages`).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
}

func TestCompletionHTTP(t *testing.T) {
	h := newHost(t, greeting)
	h.legacy("completion", "请称呼我 {{name}}")
	h.credentials()
	b := chatBody()
	h.json("POST", chatPath, b, 400)
	delete(b, "query")
	got := h.json("POST", completionPath, b, 200)
	if got["answer"] != "hello world" || got["mode"] != "completion" || got["conversation_id"] != nil {
		t.Fatal(got)
	}
	b["response_mode"] = "streaming"
	events := h.stream(completionPath, b)
	if len(events) != 3 || events[0]["event"] != "message" || events[2]["event"] != "message_end" {
		t.Fatal(events)
	}
	for _, event := range events {
		if _, exists := event["conversation_id"]; exists {
			t.Fatal(event)
		}
	}
	h.json("POST", completionPath+"/"+got["task_id"].(string)+"/stop", obj{"user": "visitor"}, 200)
}
