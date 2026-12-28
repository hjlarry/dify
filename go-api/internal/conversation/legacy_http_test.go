package conversation_test

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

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

// The plugin deliberately withholds the next token until the client is
// done. Buffering the first frame or waiting for a second token to stop
// would deadlock this exchange.
func TestLegacyStopWhileModelBlocked(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "dispatch/llm/invoke" {
			return false
		}
		mock.Send(w, mock.Delta(0, "第一句", "", nil))
		select {
		case <-release:
		case <-time.After(5 * time.Second):
			t.Error("stop waited on plugin")
		}
		return true
	})
	h.legacy("chat", "prompt")
	h.credentials()
	h.exec("UPDATE apps SET max_active_requests=1 WHERE id=$1", h.req.App)
	b := chatBody()
	b["response_mode"] = "streaming"
	resp := h.request("POST", chatPath, b, 200)
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	line, err := reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	item := frames(t, line)[0]
	if item["answer"] != "第一句" {
		t.Fatal(item)
	}
	stop := chatPath + "/" + item["task_id"].(string) + "/stop"
	h.json("POST", stop, obj{"user": "someone"}, 200)
	if err := h.json("POST", chatPath, b, 429); err["code"] != "too_many_requests" {
		t.Fatal(err)
	}
	h.json("POST", stop, obj{"user": "visitor"}, 200)
	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if final := frames(t, rest); len(final) != 1 || final[0]["event"] != "message_end" || final[0]["id"] != item["id"] {
		t.Fatal(final)
	}
	h.json("POST", stop, obj{"user": "visitor"}, 200)
	if h.count("go_message_tasks") != 0 || h.count("messages") != 1 {
		t.Fatal("generation leaked")
	}
	p := h.json("GET", "/v1/messages?user=visitor&conversation_id="+item["conversation_id"].(string), nil, 200)
	if m := p["data"].([]any)[0].(obj); m["status"] != "normal" || m["answer"] != "第一句" {
		t.Fatal(m)
	}
}

func TestDirectProviderFailure(t *testing.T) {
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "dispatch/llm/invoke" {
			return false
		}
		mock.Send(w, mock.Delta(0, "partial", "", nil))
		_ = json.NewEncoder(w).Encode(obj{"code": -500, "message": `{"error_type":"InvokeRateLimitError","message":"secret-provider-data"}`})
		return true
	})
	config := h.legacy("chat", "prompt")
	h.credentials()
	b := chatBody()
	if err := h.json("POST", chatPath, b, 429); err["code"] != "rate_limit_error" {
		t.Fatal(err)
	}
	b["response_mode"] = "streaming"
	events := h.stream(chatPath, b)
	if len(events) != 2 || events[1]["code"] != "rate_limit_error" || events[1]["event"] != "error" || events[1]["status"] != float64(429) || events[1]["message_id"] != events[0]["id"] || events[1]["task_id"] != nil {
		t.Fatal(events)
	}
	raw, _ := json.Marshal(events)
	if strings.Contains(string(raw), "secret-provider-data") {
		t.Fatal("plugin payload leaked")
	}
	var ok bool
	err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT count(*)=2 AND bool_and(status='error' AND error NOT LIKE '%secret-provider-data%' AND answer='partial') FROM messages`).Scan(&ok)
	if err != nil || !ok || h.count("go_message_tasks") != 0 {
		t.Fatal(ok, err)
	}
	h.exec("UPDATE app_model_configs SET sensitive_word_avoidance=$2 WHERE id=$1", config, sensitive)
	delete(b, "response_mode")
	h.json("POST", chatPath, b, 429)
	err = h.c.Storage.PG.QueryRow(t.Context(), `SELECT count(*)=1 FROM messages WHERE status='error' AND answer=''`).Scan(&ok)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
}
