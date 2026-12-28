package conversation_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	execution "github.com/langgenius/dify/go-api/internal/workflow/usecase"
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

func (h *host) chatRule(config string) {
	h.t.Helper()
	h.exec("UPDATE workflows SET features=$2 WHERE id=$1", h.version, `{"sensitive_word_avoidance":`+config+"}")
}

func TestChatflowInputModeration(t *testing.T) {
	h := newHost(t, greeting)
	h.chatRule(sensitive)
	b := chatBody()
	b["query"] = "拦截"
	first := h.json("POST", chatPath, b, 200)
	if first["answer"] != "换个问题" || first["mode"] != "advanced-chat" || first["workflow_run_id"] != nil {
		t.Fatal(first)
	}
	b = chatBody()
	b["inputs"], b["conversation_id"], b["response_mode"] = obj{"name": "拦截"}, first["conversation_id"], "streaming"
	events := h.stream(chatPath, b)
	if len(events) != 2 || events[0]["event"] != "message" || events[0]["answer"] != "换个问题" || events[1]["event"] != "message_end" || events[1]["message_id"] == first["message_id"] {
		t.Fatal(events)
	}
	if h.count("workflow_runs") != 0 || h.count("go_workflow_jobs") != 0 || h.count("messages") != 2 {
		t.Fatal("moderated input started a workflow")
	}
	var valid bool
	err := h.c.Storage.PG.QueryRow(t.Context(), `SELECT bool_and(answer='换个问题' AND status='normal' AND workflow_run_id IS NULL) FROM messages`).Scan(&valid)
	if err != nil || !valid {
		t.Fatal(valid, err)
	}
	h.chatRule(strings.Replace(sensitive, "keywords", "openai_moderation", 1))
	if v := h.json("POST", chatPath, chatBody(), 503); v["code"] != "moderation_unavailable" {
		t.Fatal(v)
	}
	h.chatRule(sensitive)
	b = chatBody()
	b["conversation_id"] = first["conversation_id"]
	if v := h.json("POST", chatPath, b, 200); v["answer"] != "小王，你好（3）" || h.count("workflow_runs") != 1 {
		t.Fatal(v)
	}
}

func TestChatflowReplacementJournal(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	turn, err := h.s.Chatflow(ctx, h.req)
	if err != nil {
		t.Fatal(err)
	}
	runs := h.s.Workflows.Runs
	j, ok, err := runs.Claim(ctx, turn.Run, time.Minute)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	h.exec("UPDATE messages SET answer='旧回答' WHERE id=$1", turn.Message)
	for i, item := range []struct{ kind, text, want string }{{"text_chunk", "123", "旧回答123"}, {"message_replace", "拦截", "拦截"}, {"message_replace", "替换", "替换"}, {"text_chunk", "！", "替换！"}} {
		key := "text"
		if item.kind == "message_replace" {
			key = "answer"
		}
		event, err := execution.Frame(j, item.kind, obj{key: item.text})
		if err != nil {
			t.Fatal(err)
		}
		if err = runs.Record(ctx, j, run.Change{Initial: i == 0, Events: []run.StreamEvent{event}}); err != nil {
			t.Fatal(err)
		}
		state, err := runs.StreamState(ctx, turn.Principal, turn.Run, true, false)
		if err != nil || state.Chat == nil || state.Chat.Answer != item.want {
			t.Fatal(i, state.Chat, err)
		}
	}
	j.Checkpoint = []byte("recorded")
	pos, err := runs.Position(ctx, j)
	if err != nil || pos.Answer != "替换！" {
		t.Fatal(pos, err)
	}
	end, err := execution.NewHistory(runs, j, pos).Completion(engine.Outcome{Status: engine.Succeeded}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = runs.Finish(ctx, j, end); err != nil {
		t.Fatal(err)
	}
	reply, err := runs.ChatReply(ctx, turn.Principal, turn.Run)
	if err != nil || reply.Answer != "替换！" {
		t.Fatal(reply, err)
	}
}
