package conversation_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const sensitive = `{"enabled":true,"type":"keywords","config":{"keywords":" 拦截 \r\nwOrLD","inputs_config":{"enabled":true,"preset_response":"换个问题"},"outputs_config":{"enabled":true,"preset_response":"已隐藏"}}}`

func TestLegacyModeration(t *testing.T) {
	var calls atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path == "dispatch/llm/invoke" {
			calls.Add(1)
		}
		return false
	})
	id := h.legacy("chat", "你好 {{name}}")
	h.credentials()
	set := func(v string) { h.exec("UPDATE app_model_configs SET sensitive_word_avoidance=$2 WHERE id=$1", id, v) }
	set(sensitive)
	b := chatBody()
	b["inputs"] = obj{"name": "被拦截的名字"}
	first := h.json("POST", chatPath, b, 200)
	if first["answer"] != "换个问题" || calls.Load() != 0 {
		t.Fatal(first, calls.Load())
	}
	b = chatBody()
	if v := h.json("POST", chatPath, b, 200); v["answer"] != "已隐藏" || calls.Load() != 1 {
		t.Fatal(v, calls.Load())
	}
	b["response_mode"] = "streaming"
	stream := h.stream(chatPath, b)
	if len(stream) != 2 || stream[0]["event"] != "message" || stream[0]["answer"] != "已隐藏" || stream[1]["event"] != "message_end" {
		t.Fatal(stream)
	}
	h.s.Workflows.ModerationLimits.Buffer = 5
	stream = h.stream(chatPath, b)
	if len(stream) != 3 || stream[0]["answer"] != "hello" || stream[1]["event"] != "message_replace" || stream[1]["answer"] != "已隐藏" || stream[2]["event"] != "message_end" {
		t.Fatal(stream)
	}
	if v := h.json("GET", "/v1/messages?user=visitor&conversation_id="+stream[0]["conversation_id"].(string), nil, 200); v["data"].([]any)[0].(obj)["answer"] != "已隐藏" {
		t.Fatal(v)
	}
	set(strings.Replace(sensitive, "keywords", "openai_moderation", 1))
	failed := h.json("POST", chatPath, chatBody(), 503)
	if failed["code"] != "moderation_unavailable" || calls.Load() != 3 {
		t.Fatal(failed, calls.Load())
	}
	stream = h.stream(chatPath, b)
	if len(stream) != 1 || stream[0]["event"] != "error" || stream[0]["code"] != "moderation_unavailable" || stream[0]["status"] != float64(503) {
		t.Fatal(stream)
	}
	var ok bool
	err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT bool_and(answer IN ('换个问题','已隐藏','') AND (status='error')=(answer='')) FROM messages`).Scan(&ok)
	if err != nil || !ok || h.count("go_message_tasks") != 0 {
		t.Fatal(ok, err)
	}
}
