package conversation_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func (h *host) indexText(name, content string) string {
	h.t.Helper()
	api := *h
	api.key = h.c.JSON("POST", "datasets/api-keys", obj{}, 200)["token"].(string)
	id := api.json("POST", "/v1/datasets", obj{"name": name, "indexing_technique": "economy"}, 200)["id"].(string)
	api.json("POST", "/v1/datasets/"+id+"/document/create-by-text", obj{"name": "guide", "text": content}, 200)
	worker := datasets.Worker{Service: h.s.Workflows.Knowledge}
	for range 2 {
		if ran, err := worker.RunOnce(h.t.Context()); err != nil || !ran {
			h.t.Fatal("knowledge job", err, ran)
		}
	}
	return id
}

func TestLegacyRetrieval(t *testing.T) {
	prompts := make(chan []any, 4)
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path == "dispatch/llm/invoke" {
			prompts <- c.Body["data"].(obj)["prompt_messages"].([]any)
		}
		return false
	})
	h.credentials()
	config := h.legacy("chat", "依据资料")
	ds := h.indexText("Manual", "workflow")
	other := h.indexText("Unselected", "workflow unrelated")
	settings, _ := json.Marshal(obj{"retrieval_model": "multiple", "top_k": 3, "reranking_enabled": false, "datasets": obj{"datasets": []obj{{"dataset": obj{"id": ds, "enabled": true}}, {"dataset": obj{"id": other, "enabled": false}}}}})
	h.exec(`UPDATE app_model_configs SET dataset_configs=$2,retriever_resource='{"enabled":true}' WHERE id=$1`, config, string(settings))
	b := chatBody()
	b["query"] = "workflow"
	reply := h.json("POST", chatPath, b, 200)
	got := reply["metadata"].(obj)["retriever_resources"].([]any)
	if len(got) != 1 {
		t.Fatal(got)
	}
	v := got[0].(obj)
	if v["dataset_id"] != ds || v["content"] != "workflow" || v["retriever_from"] != "api" || v["hit_count"] != nil || v["title"] != "guide" {
		t.Fatal(v)
	}
	check := func() {
		t.Helper()
		msgs := <-prompts
		text := msgs[0].(obj)["content"].(string)
		if !strings.Contains(text, "<context>\nworkflow\n</context>") || strings.Contains(text, "unrelated") || msgs[1].(obj)["content"] != "workflow" {
			t.Fatal(msgs)
		}
	}
	check()
	config = h.legacy("completion", "依据资料")
	h.exec(`UPDATE app_model_configs SET dataset_configs=$2,dataset_query_variable='name' WHERE id=$1`, config, string(settings))
	b["inputs"], b["query"] = obj{"name": "workflow"}, "ignore"
	reply = h.json("POST", completionPath, b, 200)
	if got := reply["metadata"].(obj)["retriever_resources"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	check()
	if n := h.count("dataset_queries"); n != 2 {
		t.Fatal(n)
	}
}
