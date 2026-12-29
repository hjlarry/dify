package conversation_test

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/workflowtest"
)

func TestChatflowGraphonBranch(t *testing.T) {
	graph, inputs := workflowtest.Branch(t)
	h := newHost(t, graph)
	body := chatBody()
	body["inputs"], body["query"], body["response_mode"] = inputs, inputs["query"], "blocking"
	blocking := h.json("POST", chatPath, body, 200)
	if blocking["answer"] != "only" || blocking["event"] != "message" {
		t.Fatal(blocking)
	}
	body["conversation_id"], body["response_mode"] = blocking["conversation_id"], "streaming"
	frames := h.stream(chatPath, body)
	workflowtest.CheckBranch(t, frames, true)
	ids := map[any]bool{blocking["message_id"]: true, frames[0]["message_id"]: true}
	page := h.json("GET", "/v1/messages?user=visitor&conversation_id="+blocking["conversation_id"].(string), nil, 200)
	if len(ids) != 2 || len(page["data"].([]any)) != 2 {
		t.Fatal(page)
	}
	for _, item := range page["data"].([]any) {
		m := item.(obj)
		if !ids[m["id"]] || m["answer"] != "only" || m["query"] != inputs["query"] {
			t.Fatal(m)
		}
		delete(ids, m["id"])
	}
}
