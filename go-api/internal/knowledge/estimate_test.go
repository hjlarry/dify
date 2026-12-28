package knowledge_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type estimateModel struct{ testEmbedding }

func (m estimateModel) Resolve(ctx context.Context, s provider.Scope, target provider.Target) (provider.Model, error) {
	if target.Type == "llm" {
		return provider.Model{Dispatch: provider.Dispatch{ID: provider.ID{Plugin: "langgenius/test", Name: "test"}, Tenant: s.Tenant}, Name: "summary", Type: "llm"}, nil
	}
	return m.testEmbedding.Resolve(ctx, s, target)
}
func (m estimateModel) InvokeLLM(ctx context.Context, r provider.LLMRequest, emit func(provider.Chunk) error) error {
	var chunk provider.Chunk
	text := "Q1: Question\nA1: First\nQ2: Second\nA2: Other"
	if len(r.Messages) == 1 {
		text = "<think>not part of the summary</think>digest"
	}
	chunk.Delta.Message = provider.Object{"content": text}
	return emit(chunk)
}

func TestConsoleIndexingEstimates(t *testing.T) {
	c := setup(t)
	file := upload(t, c, "first.txt", "甲    乙!!第二段")
	second := upload(t, c, "second.txt", "extra")
	path := "datasets/indexing-estimate"
	data := documentSource(file, file, second)
	req := object{"info_list": data["info_list"], "process_rule": customRule(), "indexing_technique": "economy"}
	got := c.JSON("POST", path, req, 200)
	if got["tokens"] != 0.0 || got["currency"] != "USD" || got["total_segments"] != 3.0 || got["total_price"] != 0.0 || len(got) != 5 {
		t.Fatal(got)
	}
	if !reflect.DeepEqual(got["preview"], []any{object{"content": "甲 乙"}, object{"content": "第二段"}, object{"content": "extra"}}) {
		t.Fatal(got)
	}
	u, err := c.svc.Files.Store.Upload(t.Context(), c.Tenant, file)
	if err != nil || u.Used {
		t.Fatal(err, u)
	}
	result := c.JSON("POST", "datasets/init", object{"indexing_technique": "economy", "data_source": data, "process_rule": customRule()}, 200)
	ds := result["dataset"].(object)["id"].(string)
	first := result["documents"].([]any)[0].(object)["id"].(string)
	docPath := "datasets/" + ds + "/documents/" + first + "/indexing-estimate"
	batchPath := "datasets/" + ds + "/batch/" + result["batch"].(string) + "/indexing-estimate"
	a, b := c.JSON("GET", docPath, nil, 200), c.JSON("GET", batchPath, nil, 200)
	if !reflect.DeepEqual(a, b) || a["total_segments"] != 2.0 || domain.Child(a["preview"].([]any)[0])["content"] != "甲 乙" {
		t.Fatal(a, b)
	}
	c.indexed(first)
	if v := c.JSON("GET", docPath, nil, 400); v["code"] != "document_already_finished" {
		t.Fatal(v)
	}
	req["dataset_id"] = uuid.NewString()
	c.JSON("POST", path, req, 404)
	delete(req, "dataset_id")
	req["info_list"] = documentSource(uuid.NewString())["info_list"]
	c.JSON("POST", path, req, 404)
	req["info_list"] = documentSource(file)["info_list"]
	req["indexing_technique"] = "high_quality"
	c.JSON("POST", path, req, 400)
	c.svc.Models, c.svc.Generator = estimateModel{}, estimateModel{}
	req["doc_form"] = "qa_model"
	qa := c.JSON("POST", path, req, 200)
	if qa["total_segments"] != 40.0 || len(qa["preview"].([]any)) != 0 || len(qa["qa_preview"].([]any)) != 2 {
		t.Fatal(qa)
	}
	req["doc_form"] = "text_model"
	req["process_rule"].(object)["summary_index_setting"] = object{"enable": true, "model_provider_name": "test", "model_name": "summary"}
	if preview := c.JSON("POST", path, req, 200)["preview"].([]any); preview[0].(object)["summary"] != "digest" {
		t.Fatal(preview)
	}
}
func TestHierarchicalAndRemoteSourceEstimates(t *testing.T) {
	c := setup(t)
	c.svc.ChildPreviewLimit = 2
	file := upload(t, c, "full.txt", strings.Repeat("甲。乙。", 12))
	req := object{"indexing_technique": "economy", "doc_form": "hierarchical_model", "info_list": documentSource(file)["info_list"],
		"process_rule": object{"mode": "hierarchical", "rules": object{"parent_mode": "full-doc", "subchunk_segmentation": object{"separator": "。", "max_tokens": 50}}}}
	v := c.JSON("POST", "datasets/indexing-estimate", req, 200)
	if v["total_segments"] != 1.0 || !reflect.DeepEqual(v["preview"].([]any)[0].(object)["child_chunks"], []any{"甲", "乙"}) {
		t.Fatal(v)
	}
	req["doc_form"] = "text_model"
	req["process_rule"] = object{"mode": "automatic"}
	c.svc.Web = &crawlFixture{}
	req["info_list"] = websiteSource("jinareader", "", sourceURL)["info_list"]
	v = c.JSON("POST", "datasets/indexing-estimate", req, 200)
	if v["preview"].([]any)[0].(object)["content"] != "全部" {
		t.Fatal(v)
	}
	c.svc.Notion = notionFixture{}
	c.svc.Vault = sourceVault{}
	cred := c.addSourceCredential("notion_datasource", c.Account, "only_me", `{"integration_secret":"synthetic"}`, false)
	page := uuid.NewString()
	info := notionSource(cred, page)["info_list"].(object)
	notionPath := "datasets/notion-indexing-estimate"
	body := object{"notion_info_list": info["notion_info_list"], "process_rule": object{"mode": "automatic"}}
	got := c.JSON("POST", notionPath, body, 200)
	if len(got) != 3 || got["total_segments"] != 1.0 || !reflect.DeepEqual(got["preview"], []any{object{"content": "synthetic:" + page + ":page", "child_chunks": nil, "summary": nil}}) {
		t.Fatal(got)
	}
}
func (estimateModel) Schema(context.Context, provider.Model) (domain.Object, error) {
	return domain.Object{}, nil
}
