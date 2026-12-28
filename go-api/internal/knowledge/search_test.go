package knowledge_test

import (
	"os"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLegacyDatasetRetrieval(t *testing.T) {
	c := setup(t)
	db, key := c.Storage.PG, c.key()
	const ds = "be1e2578-8f6c-432e-a173-cb23ad673c49"
	pgtest.Exec(t, db, "UPDATE datasets SET id=$2 WHERE id=$1", c.economy(key, "legacy"), ds)
	var docs []string
	for i, node := range []string{"legacy-a", "legacy-b", "legacy-hidden"} {
		id := c.createText(key, ds, node, "source", nil)
		docs = append(docs, id)
		c.indexed(id)
		metadata := []string{`{"category":"one","rank":"2"}`, `{"category":"two%_","rank":2}`, `{"category":"secret","rank":3}`}[i]
		pgtest.Exec(t, db, "UPDATE documents SET doc_metadata=$2,enabled=$3 WHERE id=$1", id, metadata, i != 2)
		pgtest.Exec(t, db, `INSERT INTO document_segments(tenant_id,dataset_id,document_id,position,content,word_count,tokens,hit_count,status,completed_at,created_by,index_node_id)
   VALUES($1,$2,$3,1,$4::text,4,0,7,'completed',now(),$5,$4::text)`, c.Tenant, ds, id, node, c.Account)
	}
	raw, err := os.ReadFile("testdata/legacy-keywords.json")
	if err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "INSERT INTO dataset_keyword_tables(dataset_id,keyword_table) VALUES($1,$2)", ds, string(raw))
	path := "/" + ds
	retrieve := path + "/retrieve"
	c.call("", "POST", retrieve, object{}, 401)
	c.call(key, "POST", retrieve, object{"query": ""}, 400)
	c.call(key, "POST", retrieve, object{"query": "Dify", "retrieval_model": object{"top_k": 1}}, 400)
	assertTop := func(want string, result object) {
		t.Helper()
		rows := result["records"].([]any)
		if want == "" {
			if len(rows) != 0 {
				t.Fatal(result)
			}
			return
		}
		if len(rows) != 1 {
			t.Fatal(result)
		}
		hit := rows[0].(object)
		s := hit["segment"].(object)
		if s["content"] != want || s["sign_content"] != want || s["document"].(object)["name"] != want || hit["score"] != 0.0 || len(s["keywords"].([]any)) != 0 {
			t.Fatal(result)
		}
	}
	model := object{"top_k": 1, "search_method": "semantic_search", "reranking_enable": false, "score_threshold_enabled": false}
	body := object{"query": "Dify 知识库", "retrieval_model": model}
	assertTop("legacy-a", c.call(key, "POST", retrieve, body, 200))
	assertTop("legacy-b", c.call(key, "POST", path+"/hit-testing", object{"query": "workflow"}, 200))
	condition := func(name, op string, value any) object {
		return object{"name": name, "comparison_operator": op, "value": value}
	}
	filter := func(logic string, conditions ...object) {
		model["metadata_filtering_conditions"] = object{"logical_operator": logic, "conditions": conditions}
	}
	filter("and", condition("rank", "≥", 2), condition("category", "contains", "%_"))
	assertTop("legacy-b", c.JSON("POST", "datasets"+path+"/hit-testing", body, 200))
	filter("or", condition("rank", "=", 100), condition("category", "in", []string{"two%_"}))
	assertTop("legacy-b", c.call(key, "POST", retrieve, body, 200))
	filter("and", condition("rank", "is", "2"), condition("missing", "not in", "one,two"))
	assertTop("legacy-a", c.call(key, "POST", retrieve, body, 200))
	filter("and", condition("rank", "after", 500))
	assertTop("", c.call(key, "POST", retrieve, body, 200))
	history := c.JSON("GET", "datasets"+path+"/queries", nil, 200)
	if history["total"] != 5.0 {
		t.Fatal("empty metadata match was recorded", history)
	}
	delete(model, "metadata_filtering_conditions")
	if err = c.svc.Files.Objects.Create(t.Context(), keyword.ObjectKey(c.Tenant, ds), raw); err != nil {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE dataset_keyword_tables SET data_source_type='file',keyword_table='' WHERE dataset_id=$1", ds)
	assertTop("legacy-a", c.call(key, "POST", retrieve, body, 200))
	c.call(key, "PATCH", path+"/documents/status/disable", object{"document_ids": docs[:1]}, 200)
	assertTop("legacy-b", c.call(key, "POST", retrieve, body, 200))
	c.call(key, "DELETE", path+"/documents/"+docs[1], nil, 204)
	assertTop("", c.call(key, "POST", retrieve, body, 200))
	c.call(key, "PATCH", path+"/documents/status/enable", object{"document_ids": docs[:1]}, 200)
	assertTop("legacy-a", c.call(key, "POST", retrieve, body, 200))
}
