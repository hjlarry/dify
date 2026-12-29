package conversation_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestSuggestedQuestions(t *testing.T) {
	prompts := make(chan obj, 8)
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path != "dispatch/llm/invoke" {
			return false
		}
		prompts <- c.Body["data"].(obj)
		mock.Send(w, mock.Delta(0, `result: ["中[文]",1,["nested"],"下一步？"] end`, "stop", nil))
		return true
	})
	body := chatBody()
	first := h.json("POST", chatPath, body, 200)
	path := "/v1/messages/" + first["message_id"].(string) + "/suggested?user="
	if e := h.json("GET", path+"visitor", nil, 403); e["code"] != "app_suggested_questions_after_answer_disabled" {
		t.Fatal(e)
	}
	h.json("GET", path+"stranger", nil, 404)
	h.exec(`UPDATE workflows SET features='{"suggested_questions_after_answer":{"enabled":true,"prompt":"继续","model":{"provider":"absent","name":"unknown","completion_params":{"temperature":0.7}}}}' WHERE id=$1`, h.version)
	empty := h.json("GET", path+"visitor", nil, 200)
	if list, ok := empty["data"].([]any); !ok || len(list) != 0 || empty["result"] != "success" {
		t.Fatal(empty)
	}
	h.credentials()
	body["conversation_id"] = first["conversation_id"]
	for _, q := range []string{"second", "third", "last"} {
		body["query"] = q
		h.json("POST", chatPath, body, 200)
	}
	result := h.json("GET", path+"visitor", nil, 200)
	data, ok := result["data"].([]any)
	if !ok || len(data) != 2 || data[0] != "中[文]" || data[1] != "下一步？" {
		t.Fatal(result)
	}
	var invoke obj
	select {
	case invoke = <-prompts:
	default:
		t.Fatal("no generation")
	}
	prompt := invoke["prompt_messages"].([]any)[0].(obj)["content"].(string)
	if strings.Contains(prompt, "你好") || !strings.HasPrefix(prompt, "Human: second\nAssistant: ") || !strings.Contains(prompt, "Human: last\n") || !strings.Contains(prompt, "继续\nYou must output a JSON array") || !strings.HasSuffix(prompt, "\nquestions:\n") {
		t.Fatal(prompt)
	}
	if params := invoke["model_parameters"].(obj); params["temperature"] != float64(0) || params["max_tokens"] != float64(256) {
		t.Fatal(params)
	}
	// Rebranch the most recent turn to bypass the intervening answer.
	h.exec(`UPDATE messages SET parent_message_id=(SELECT id FROM messages WHERE conversation_id=$1 AND query='second')
 WHERE conversation_id=$1 AND query='last'`, first["conversation_id"])
	h.json("GET", path+"visitor", nil, 200)
	select {
	case invoke = <-prompts:
	default:
		t.Fatal("no branch generation")
	}
	prompt = invoke["prompt_messages"].([]any)[0].(obj)["content"].(string)
	if strings.Contains(prompt, "third") || !strings.Contains(prompt, "second") || !strings.Contains(prompt, "last") {
		t.Fatal(prompt)
	}
}

// Read the pinned model configuration even if the application was edited
// after this message. The Web cursor must belong to the passport holder.
func TestWebSuggestions(t *testing.T) {
	calls := make(chan obj, 3)
	var mode atomic.Int32
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path == "dispatch/llm/num_tokens" && mode.Load() == 1 || c.Path == "dispatch/llm/invoke" && mode.Load() == 2 {
			http.Error(w, "private plugin error", 500)
			return true
		}
		if c.Path != "dispatch/llm/invoke" || mode.Load() == 0 {
			return false
		}
		calls <- c.Body["data"].(obj)
		mock.Send(w, mock.Delta(0, `["answer"]`, "stop", nil))
		return true
	})
	h.openWeb()
	h.credentials()
	id := h.legacy("chat", "v1")
	h.exec(`UPDATE app_model_configs SET suggested_questions_after_answer='{"enabled":true,"model":{"provider":"langgenius/demo/demo","name":"test-chat","completion_params":{"temperature":0.5,"max_output_tokens":-1,"stop":["END"]}}}' WHERE id=$1`, id)
	reply := h.json("POST", "/api/chat-messages", chatBody(), 200)
	h.legacy("chat", "v2")
	path := "/api/messages/" + reply["message_id"].(string) + "/suggested-questions"
	mode.Store(1)
	if e := h.json("GET", path, nil, 400); e["code"] != "completion_request_error" || strings.Contains(e["message"].(string), "private") {
		t.Fatal(e)
	}
	mode.Store(2)
	if got := h.json("GET", path, nil, 200); len(got["data"].([]any)) != 0 {
		t.Fatal(got)
	}
	mode.Store(3)
	got := h.json("GET", path, nil, 200)
	if _, found := got["result"]; found || len(got["data"].([]any)) != 1 {
		t.Fatal(got)
	}
	var invoke obj
	select {
	case invoke = <-calls:
	default:
		t.Fatal("no configured-model call")
	}
	params := invoke["model_parameters"].(obj)
	if len(params) != 1 || params["temperature"] != 0.5 || invoke["stop"].([]any)[0] != "END" {
		t.Fatal(params)
	}
	h.exec(`UPDATE conversations SET override_model_configs='{"model":{},"suggested_questions_after_answer":{"enabled":false}}' WHERE id=$1`, reply["conversation_id"])
	h.json("GET", path, nil, 403)
}
