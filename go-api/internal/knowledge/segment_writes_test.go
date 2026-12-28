package knowledge_test

import (
	"context"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"testing"
	"unicode/utf8"
)

func (c *fixture) indexed(id string) {
	pgtest.Exec(c.T, c.Storage.PG, "UPDATE documents SET indexing_status='completed',completed_at=now(),word_count=0 WHERE tenant_id=$1 AND id=$2", c.Tenant, id)
}

func TestDocumentAndSegmentLifecycle(t *testing.T) {
	c := setup(t)
	key := c.key()
	ds := c.economy(key, "hierarchy")
	doc := c.createText(key, ds, "稿件", "原稿", object{"doc_form": "hierarchical_model", "process_rule": object{"mode": "hierarchical", "rules": object{"pre_processing_rules": []object{}, "segmentation": object{"max_tokens": 80}, "subchunk_segmentation": object{"max_tokens": 30}}}})
	root := "/" + ds + "/documents/" + doc
	segs := root + "/segments"
	add := func(want int, items ...object) object {
		t.Helper()
		return c.call(key, "POST", segs, object{"segments": items}, want)
	}
	add(404, object{"content": "not ready"})
	c.indexed(doc)
	add(400, object{"content": "a"}, object{"content": " "})
	add(404, object{"content": "a"}, object{"content": "b", "attachment_ids": []string{uuid.NewString()}})
	if got := c.call(key, "GET", segs, nil, 200); got["total"] != 0.0 {
		t.Fatal("batch partially inserted", got)
	}
	file := upload(t, c, "source.txt", "attachment")
	created := add(200, object{"content": "知识库", "attachment_ids": []string{file}, "keywords": []string{"检索"}}, object{"content": "xyz"})
	items := created["data"].([]any)
	row, other := items[0].(object), items[1].(object)
	if row["index_node_hash"] != domain.TextHash("知识库") || row["word_count"] != 3.0 || row["status"] != "completed" || len(row["attachments"].([]any)) != 1 || created["doc_form"] != "hierarchical_model" {
		t.Fatal(created)
	}
	first, second := row["id"].(string), other["id"].(string)
	item := segs + "/" + first
	edit := func(v object, want int) object { return c.call(key, "POST", item, object{"segment": v}, want) }
	edit(object{"content": "drop", "enabled": false}, 400)
	if v := edit(object{"enabled": false}, 200)["data"].(object); v["enabled"] != false || v["disabled_by"] != c.Account {
		t.Fatal(v)
	}
	edit(object{"content": "blocked"}, 400)
	edit(object{"enabled": true}, 200)
	if v := edit(object{"content": "增量", "keywords": []string{}, "attachment_ids": []string{}}, 200)["data"].(object); v["content"] != "增量" || len(v["attachments"].([]any)) != 0 || v["index_node_id"] != row["index_node_id"] {
		t.Fatal(v)
	}
	c.JSON("PATCH", "datasets"+root+"/segment/disable?segment_id="+second, nil, 200)
	c.JSON("PATCH", "datasets"+root+"/segment/enable?segment_id="+second, nil, 200)
	manual := c.JSON("POST", "datasets"+root+"/segment", object{"content": "manual"}, 200)["data"].(object)
	if manual["position"] != 3.0 {
		t.Fatal(manual)
	}
	c.JSON("PATCH", "datasets"+segs+"/"+manual["id"].(string), object{"content": "爱"}, 200)
	c.JSON("DELETE", "datasets"+segs+"?segment_id="+manual["id"].(string), nil, 204)
	if got := c.JSON("GET", "datasets/"+ds+"/documents", nil, 200)["data"].([]any)[0].(object); got["word_count"] != 5.0 {
		t.Fatal(got)
	}
	children := item + "/child_chunks"
	one := c.call(key, "POST", children, object{"content": "甲"}, 200)["data"].(object)
	childID := one["id"].(string)
	if one["segment_id"] != first || one["type"] != "customized" || one["position"] != 1.0 {
		t.Fatal(one)
	}
	c.JSON("POST", "datasets"+children, object{"content": "remove"}, 200)
	c.call(key, "PATCH", segs+"/"+second+"/child_chunks/"+childID, object{"content": "wrong owner"}, 404)
	c.call(key, "PATCH", children+"/"+childID, object{"content": "乙"}, 200)
	changed := c.JSON("PATCH", "datasets"+children, object{"chunks": []object{{"id": childID, "content": "丙"}, {"content": "new"}}}, 200)["data"].([]any)
	if len(changed) != 2 || changed[0].(object)["id"] != childID || changed[1].(object)["position"] != 3.0 {
		t.Fatal(changed)
	}
	if v := c.call(key, "GET", item, nil, 200)["data"].(object)["child_chunks"].([]any); len(v) != 2 || v[0].(object)["content"] != "丙" {
		t.Fatal(v)
	}
	c.call(key, "DELETE", children+"/"+childID, nil, 204)
	c.call(key, "DELETE", children+"/"+childID, nil, 404)
	c.call(key, "DELETE", item, nil, 204)
	c.call(key, "GET", item, nil, 404)
	c.call(key, "DELETE", root, nil, 204)
	var left int
	if err := c.Storage.PG.QueryRow(t.Context(), "SELECT count(*) FROM child_chunks WHERE document_id=$1", doc).Scan(&left); err != nil || left != 0 {
		t.Fatal(err, left)
	}
}

type testEmbedding struct{ beforeCount func(context.Context) error }

func (m testEmbedding) Resolve(ctx context.Context, a provider.Scope, t provider.Target) (provider.Model, error) {
	if t.Type != "text-embedding" || a.Tenant == "" {
		return provider.Model{}, provider.ErrInvalid
	}
	return provider.Model{Dispatch: provider.Dispatch{Tenant: a.Tenant, ID: provider.ID{Plugin: "langgenius/test", Name: "test"}}, Name: "tiny", Type: "text-embedding"}, nil
}
func (m testEmbedding) EmbeddingTokens(ctx context.Context, model provider.Model, texts []string) ([]int, error) {
	if model.Name != "tiny" {
		return nil, provider.ErrInvalid
	}
	if m.beforeCount != nil {
		if err := m.beforeCount(ctx); err != nil {
			return nil, err
		}
	}
	out := make([]int, len(texts))
	for i, text := range texts {
		out[i] = utf8.RuneCountInString(text)
	}
	return out, nil
}

func TestQASegmentEdits(t *testing.T) {
	c := setup(t)
	key := c.key()
	c.svc.Models = testEmbedding{}
	c.svc.TokenCounter = testEmbedding{}
	ds := c.call(key, "POST", "", object{"name": "Q&A", "indexing_technique": "high_quality", "embedding_model_provider": "test", "embedding_model": "tiny"}, 200)["id"].(string)
	doc := c.createText(key, ds, "qa", "qa", object{"doc_form": "qa_model"})
	c.indexed(doc)
	path := "/" + ds + "/documents/" + doc + "/segments"
	c.call(key, "POST", path, object{"segments": []object{{"content": "问"}}}, 400)
	original := c.call(key, "POST", path, object{"segments": []object{{"content": "问", "answer": "回答"}}}, 200)["data"].([]any)[0].(object)
	if original["tokens"] != 1.0 || original["word_count"] != 3.0 {
		t.Fatal(original)
	}
	id := original["id"].(string)
	edit := func(body object, want int) object {
		return c.call(key, "POST", path+"/"+id, object{"segment": body}, want)
	}
	updated := edit(object{"answer": "答案2", "summary": "摘要"}, 200)["data"].(object)
	if updated["tokens"] != 4.0 || updated["word_count"] != 4.0 || updated["summary"] != "摘要" || updated["content"] != "问" {
		t.Fatal(updated)
	}
	edit(object{"answer": "  "}, 400)
	c.svc.TokenCounter = testEmbedding{beforeCount: func(ctx context.Context) error {
		_, err := c.Storage.PG.Exec(ctx, "UPDATE document_segments SET answer='parallel' WHERE id=$1", id)
		return err
	}}
	edit(object{"content": "expired"}, 400)
	if got := c.call(key, "GET", path+"/"+id, nil, 200)["data"].(object); got["answer"] != "parallel" || got["content"] != "问" {
		t.Fatal(got)
	}
}

func TestRegenerateHierarchicalSegments(t *testing.T) {
	c := setup(t)
	key := c.key()
	ds := c.highQuality(key, "parent")
	doc := c.createText(key, ds, "source", "first", object{"doc_form": "hierarchical_model", "process_rule": object{
		"mode": "hierarchical", "rules": object{"pre_processing_rules": []object{}, "segmentation": object{"max_tokens": 90}, "subchunk_segmentation": object{"separator": "!", "max_tokens": 65}}}})
	c.indexed(doc)
	if err := c.svc.Ingest(t.Context(), c.claim("ingest")); err != nil {
		t.Fatal(err)
	}
	path := "/" + ds + "/documents/" + doc + "/segments"
	row := c.call(key, "POST", path, object{"segments": []object{{"content": "one!two"}}}, 200)["data"].([]any)[0].(object)
	item := path + "/" + row["id"].(string)
	children := func() []any { return c.call(key, "GET", item, nil, 200)["data"].(object)["child_chunks"].([]any) }
	old := children()
	if len(old) != 2 || old[0].(object)["content"] != "one" || old[1].(object)["content"] != "two" {
		t.Fatal(old)
	}
	j := c.claim("refresh")
	w, err := c.svc.Store.IndexWork(t.Context(), j)
	if err != nil || len(w.Segments) != 1 || len(w.Segments[0].Children) != 2 {
		t.Fatal(w, err)
	}
	c.call(key, "POST", item+"/child_chunks", object{"content": "manual"}, 200)
	c.call(key, "POST", item, object{"segment": object{"content": "three!four"}}, 200)
	if got := children(); len(got) != 3 || got[0].(object)["id"] != old[0].(object)["id"] || got[2].(object)["content"] != "manual" {
		t.Fatal(got)
	}
	c.call(key, "POST", item, object{"segment": object{"regenerate_child_chunks": true}}, 200)
	if got := children(); len(got) != 2 || got[0].(object)["id"] == old[0].(object)["id"] || got[0].(object)["content"] != "three" || got[1].(object)["content"] != "four" {
		t.Fatal(got)
	}
	var removed int
	if err = c.Storage.PG.QueryRow(t.Context(), `SELECT jsonb_array_length((SELECT details->'nodes' FROM go_knowledge_jobs WHERE document_id=$1 ORDER BY id DESC LIMIT 1))`, doc).Scan(&removed); err != nil || removed != 3 {
		t.Fatal(err, removed)
	}
}
