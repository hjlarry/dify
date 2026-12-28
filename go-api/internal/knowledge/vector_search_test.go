package knowledge_test

import (
	"context"
	"math"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func hybridOptions() object {
	return object{"search_method": "hybrid_search", "top_k": 3, "score_threshold_enabled": true, "score_threshold": .8, "reranking_enable": true, "reranking_mode": "weighted_score", "weights": object{
		"vector_setting":  object{"vector_weight": .2, "embedding_provider_name": "test", "embedding_model_name": "tiny"},
		"keyword_setting": object{"keyword_weight": .8}},
	}
}

func TestHybridRetrievalAndCitations(t *testing.T) {
	t.Setenv("VECTOR_STORE", "qdrant")
	c := setup(t)
	key := c.key()
	ds := c.highQuality(key, "rank")
	v := c.vectors()
	doc := c.createText(key, ds, "Guide", "workflow!!knowledge", object{"process_rule": customRule()})
	c.ingest()
	c.refresh()
	var a, b domain.Point
	for _, p := range v.rows {
		p.Vector = nil
		switch p.Content {
		case "workflow":
			a = p
		case "knowledge":
			b = p
		}
	}
	a.Score = .2
	b.Score = .97
	stale := b
	stale.Score = 1
	stale.Hash = "old revision"
	fake := a
	fake.Score = .99
	fake.Document = ds
	v.search = func(k domain.Index, q domain.VectorQuery) []domain.Point {
		if q.Text != "" {
			p := a
			p.Score = .12
			return []domain.Point{p, fake}
		}
		ra, rb := a, b
		ra.Content = "untrusted"
		rb.Content = "untrusted"
		return []domain.Point{stale, rb, ra}
	}
	options := hybridOptions()
	retrieve := func() []any {
		t.Helper()
		return c.call(key, "POST", "/"+ds+"/retrieve", object{"query": "workflow", "retrieval_model": options}, 200)["records"].([]any)
	}
	assert := func(want string, score float64) {
		t.Helper()
		got := retrieve()
		if want == "" && len(got) == 0 {
			return
		}
		if len(got) != 1 {
			t.Fatalf("wanted %s: %v", want, got)
		}
		rec := got[0].(object)
		seg := rec["segment"].(object)
		parent := seg["document"].(object)
		if seg["content"] != want || seg["sign_content"] != want || parent["name"] != "Guide" || parent["id"] != doc || math.Abs(rec["score"].(float64)-score) > 1e-9 || len(rec["child_chunks"].([]any)) != 0 || len(rec["files"].([]any)) != 0 || rec["summary"] != nil {
			t.Fatal(rec)
		}
	}
	assert("workflow", .84)
	if len(v.calls) != 2 {
		t.Fatal(v.calls)
	}
	for _, q := range v.calls {
		if q.Threshold != 0 || q.Limit != 3 || q.Text == "" && (len(q.Vector) != 2 || math.Abs(q.Vector[0]-.6) > .00001) {
			t.Fatal(q)
		}
	}
	options["reranking_enable"] = false
	options["reranking_mode"] = 42
	options["weights"] = "unused"
	options["reranking_model"] = "unused"
	assert("knowledge", .97)
	options["search_method"] = "semantic_search"
	assert("knowledge", .97)
	if v.calls[len(v.calls)-1].Threshold != .8 {
		t.Fatal(v.calls)
	}
	options["search_method"] = "full_text_search"
	options["score_threshold_enabled"] = false
	options["score_threshold"] = "unused"
	assert("workflow", .12)
	options = hybridOptions()
	options["reranking_mode"] = "reranking_model"
	options["reranking_model"] = object{"provider": "test", "model": "rank"}
	options["weights"] = "unused"
	calls := 0
	c.svc.Rank = func(ctx context.Context, q domain.RerankRequest) (domain.Ranking, error) {
		calls++
		if q.Caller.Tenant != c.Tenant || q.Query != "workflow" || !slices.Equal(q.Documents, []string{"knowledge", "workflow"}) || q.TopN != 2 || q.Threshold == nil || *q.Threshold != .8 || q.Model == nil || q.Model.Model != "rank" {
			t.Fatal(q)
		}
		if calls == 2 {
			pgtest.Exec(t, c.Storage.PG, "UPDATE documents SET enabled=false WHERE id=$1", doc)
		}
		return domain.Ranking{Docs: []domain.Score{{Index: 1, Score: .99}, {Index: 0, Score: .49}}}, nil
	}
	assert("workflow", .99)
	assert("", 0)
	assert("", 0)
	if calls != 2 {
		t.Fatal("sent disabled content to rerank", calls)
	}
	pgtest.Exec(t, c.Storage.PG, `UPDATE documents SET enabled=true,doc_metadata='{"team":"ops"}' WHERE id=$1`, doc)
	options = hybridOptions()
	options["metadata_filtering_conditions"] = object{"conditions": []object{{"name": "team", "comparison_operator": "is", "value": "dev"}}}
	before := len(v.calls)
	assert("", 0)
	if len(v.calls) != before {
		t.Fatal("sent filtered query to vector store")
	}
	options["metadata_filtering_conditions"] = object{"conditions": []object{{"name": "team", "comparison_operator": "is", "value": "ops"}}}
	assert("workflow", .84)
	for _, q := range v.calls[before:] {
		if !slices.Equal(q.Documents, []string{doc}) {
			t.Fatal(q)
		}
	}
	c.call(key, "DELETE", "/"+ds+"/documents/"+doc, nil, 204)
	options = hybridOptions()
	assert("", 0)
	if err := c.svc.Refresh(t.Context(), c.claim("purge")); err != nil || len(v.rows) != 0 {
		t.Fatal(v.rows, err)
	}
}
