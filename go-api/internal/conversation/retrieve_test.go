package conversation_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	datasets "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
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
	checkApp := h.applicationExports()
	checkActivity := h.activityQueue()
	reply := h.json("POST", chatPath, b, 200)
	checkActivity(map[string]int{"dify.dataset.retrieval": 1, "dify.message.run": 1})
	checkApp(2)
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
	h.exec(`UPDATE app_model_configs SET retriever_resource='{"enabled":false}' WHERE id=$1`, config)
	reply = h.json("POST", chatPath, b, 200)
	if got := reply["metadata"].(obj)["retriever_resources"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	check()
	if n := h.count("dataset_queries"); n != 2 {
		t.Fatal(n)
	}
}
func (h *host) bindImages(ds string) (string, string, string) {
	t := h.t
	t.Helper()
	var seg string
	err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT id::text FROM document_segments WHERE dataset_id=$1", ds).Scan(&seg)
	if err != nil {
		t.Fatal(err)
	}
	save := func(content string) string {
		f, err := h.s.Workflows.Knowledge.Files.Save(t.Context(), knowledge.Scope{Tenant: h.req.Tenant, Account: h.c.Account}, knowledge.FileInput{Name: "asset.png", Media: "image/png", Data: []byte(content)}, false)
		if err != nil {
			t.Fatal(err)
		}
		return f.ID
	}
	a, b := save("selected-image-payload"), save("private-image-payload")
	h.exec(`INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id)
 SELECT uuid_generate_v4(),tenant_id,dataset_id,document_id,id,$2 FROM document_segments WHERE id=$1`, seg, a)
	return seg, a, b
}

func TestLegacyContextImages(t *testing.T) {
	prompts := make(chan []any, 4)
	h := pluginHost(t, greeting, func(w http.ResponseWriter, c mock.Call) bool {
		if c.Path == "dispatch/llm/invoke" {
			prompts <- c.Body["data"].(obj)["prompt_messages"].([]any)
		}
		return false
	})
	h.credentials()
	config := h.legacy("chat", "描述")
	ds := h.indexText("Images", "workflow")
	seg, bound, private := h.bindImages(ds)
	settings, _ := json.Marshal(obj{"retrieval_model": "multiple", "reranking_enabled": false, "datasets": obj{"datasets": []obj{{"dataset": obj{"id": ds, "enabled": true}}}}})
	h.exec(`UPDATE app_model_configs SET dataset_configs=$2,file_upload='{"enabled":true,"image":{"enabled":true,"detail":"high"}}' WHERE id=$1`, config, string(settings))
	b := chatBody()
	b["query"] = "workflow"
	h.json("POST", chatPath, b, 200)
	msgs := <-prompts
	parts := msgs[1].(obj)["content"].([]any)
	if len(parts) != 2 || parts[0].(obj)["base64_data"] != base64.StdEncoding.EncodeToString([]byte("selected-image-payload")) || parts[1].(obj)["data"] != "workflow" {
		t.Fatal(msgs)
	}
	o := run.RunOwner{Tenant: h.req.Tenant, App: h.req.App, Role: h.req.Role, User: h.req.User}
	forged := &knowledge.Result{Sources: []obj{{"metadata": obj{"segment_id": seg, "_source": "knowledge"}, "files": []obj{{"id": bound}, {"id": private}}}}}
	h.exec("DELETE FROM segment_attachment_bindings WHERE segment_id=$1", seg)
	if _, images, err := h.s.Workflows.PromptMedia(t.Context(), o, forged); err != nil || len(images) != 0 {
		t.Fatal(images, err)
	}
	b["files"] = []obj{{"transfer_method": "local_file", "type": "image", "upload_file_id": bound}}
	h.json("POST", chatPath, b, 400)
}
func TestChatflowRetrievalImages(t *testing.T) {
	prompts := make(chan []any, 4)
	h := pluginHost(t, memoryChat, func(w http.ResponseWriter, c mock.Call) bool {
		switch c.Path {
		case "dispatch/model/schema":
			mock.Send(w, obj{"model_schema": obj{"model": "test-chat", "model_type": "llm", "model_properties": obj{"mode": "chat"}, "features": []string{"vision"}}})
			return true
		case "dispatch/llm/invoke":
			prompts <- c.Body["data"].(obj)["prompt_messages"].([]any)
		}
		return false
	})
	h.credentials()
	ds := h.indexText("Images", "workflow")
	seg, bound, private := h.bindImages(ds)
	graph := strings.NewReplacer(
		`{"id":"m"`, `{"id":"k","data":{"title":"Search","type":"knowledge-retrieval","query_variable_selector":["sys","query"],"dataset_ids":["`+ds+`"],"retrieval_mode":"multiple","multiple_retrieval_config":{"top_k":4,"reranking_enable":false}}},{"id":"m"`,
		`"text":"sys"`, `"text":"{{#context#}}"`,
		`"memory":`, `"vision":{"enabled":true},"context":{"enabled":true,"variable_selector":["k","result"]},"memory":`,
		`"source":"s","target":"m"`, `"source":"s","target":"k"},{"source":"k","target":"m"`,
	).Replace(memoryChat)
	h.exec(`UPDATE workflows SET graph=$1,features='{"retriever_resource":{"enabled":true}}' WHERE id=$2`, graph, h.version)
	b := chatBody()
	b["query"] = "workflow"
	reply := h.json("POST", chatPath, b, 200)
	got := reply["metadata"].(obj)["retriever_resources"].([]any)
	if len(got) != 1 || got[0].(obj)["segment_id"] != seg {
		t.Fatal(reply)
	}
	msgs := <-prompts
	parts, ok := msgs[1].(obj)["content"].([]any)
	if !ok || len(parts) != 2 || parts[0].(obj)["base64_data"] != base64.StdEncoding.EncodeToString([]byte("selected-image-payload")) {
		t.Fatal(msgs)
	}
	var id string
	if err := h.c.Storage.PG.QueryRow(t.Context(), "SELECT workflow_run_id::text FROM messages WHERE id=$1", reply["id"]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	owner := run.RunOwner{App: h.req.App, Tenant: h.req.Tenant, Role: h.req.Role, User: h.req.User, Run: id, Workflow: h.version}
	h.exec(`INSERT INTO segment_attachment_bindings(id,tenant_id,dataset_id,document_id,segment_id,attachment_id)
 SELECT uuid_generate_v4(),tenant_id,dataset_id,document_id,id,$2 FROM document_segments WHERE id=$1`, seg, private)
	// New bindings after a pause cannot expand the originally selected set.
	images, err := h.s.Workflows.Runs.RetrievedImages(t.Context(), owner, seg, []string{private})
	if err != nil || len(images) != 1 || images[0] != bound {
		t.Fatal(images, err)
	}
	owner.Run = h.version
	images, err = h.s.Workflows.Runs.RetrievedImages(t.Context(), owner, seg, []string{bound})
	if err != nil || len(images) != 0 {
		t.Fatal(images, err)
	}
}
