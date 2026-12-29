package acceptance_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

const graphKnowledge = `{"nodes":[
 {"id":"start","data":{"type":"start","variables":[{"variable":"query","type":"text-input","required":true}]}},
 {"id":"kb","data":{"type":"knowledge-retrieval","dataset_ids":["%s"],"retrieval_mode":"multiple","query_variable_selector":["start","query"],"multiple_retrieval_config":{"top_k":2,"reranking_enable":false}}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"sources","value_selector":["kb","result"],"value_type":"array[object]"}]}}
],"edges":[{"source":"start","target":"kb"},{"source":"kb","target":"end"}]}`

func (d *deployment) await(what string, ready func() bool) {
	d.T.Helper()
	until := time.Now().Add(20 * time.Second)
	for !ready() {
		if time.Now().After(until) {
			d.T.Fatal("timed out waiting for " + what)
		}
		time.Sleep(70 * time.Millisecond)
	}
}

func TestLegacyKnowledgeJourney(t *testing.T) {
	pg := pgtest.Open(t)
	d := isolated(t, pg, mock.New(t, func(w http.ResponseWriter, r *http.Request, c mock.Call) {
		if !mock.Model(w, c) {
			t.Error(c.Path)
			http.NotFound(w, r)
		}
	}))
	stop := d.start("api")
	d.Login()
	ds := d.JSON("POST", "datasets", object{"name": "Expeditions", "indexing_technique": "economy"}, 201)["id"].(string)
	key := d.JSON("POST", "datasets/api-keys", object{"dataset_ids": []string{ds}}, 200)["token"].(string)
	path := "/v1/datasets/" + ds
	create := object{"name": "Guide", "text": "The penguin colony is by the fjord.", "indexing_technique": "economy", "process_rule": object{"mode": "automatic"}}
	doc := d.json(key, "POST", path+"/document/create-by-text", create, 200)["document"].(object)["id"].(string)
	url := path + "/documents/" + doc
	state := func() any { return d.json(key, "GET", url, nil, 200)["display_status"] }
	if state() != "queuing" {
		t.Fatal("document did not wait for an index worker")
	}
	// Both the uploaded source and its queued work have to survive a restart.
	stop()
	d.start("api")
	worker := d.start("worker")
	_, appKey := d.publish(fmt.Sprintf(graphKnowledge, ds))
	d.service(appKey, "GET", url, nil, 401)
	lookup := func(query string) []any {
		t.Helper()
		return d.json(key, "POST", path+"/retrieve", object{"query": query}, 200)["records"].([]any)
	}
	workflow := func(query string) []any {
		t.Helper()
		data := object{"inputs": object{"query": query}, "response_mode": "blocking", "user": "dataset-reader"}
		report := d.json(appKey, "POST", "/v1/workflows/run", data, 200)["data"].(object)
		if report["status"] != "succeeded" {
			t.Fatal("retrieval failed", report)
		}
		return report["outputs"].(object)["sources"].([]any)
	}
	verify := func(query, name, content string) string {
		t.Helper()
		d.await("document indexing", func() bool {
			status := state()
			if status == "error" {
				t.Fatal(d.json(key, "GET", url, nil, 200))
			}
			return status == "available" && len(lookup(query)) > 0
		})
		hits := lookup(query)
		if len(hits) != 1 {
			t.Fatal(hits)
		}
		seg := hits[0].(object)["segment"].(object)
		id := seg["id"].(string)
		if uuid.Validate(id) != nil || seg["document"].(object)["id"] != doc || seg["content"] != content {
			t.Fatal("incorrect document hit", seg)
		}
		refs := workflow(query)
		if len(refs) != 1 {
			t.Fatal(refs)
		}
		ref := refs[0].(object)
		meta := ref["metadata"].(object)
		if ref["title"] != name || ref["content"] != content || meta["dataset_id"] != ds || meta["document_id"] != doc || meta["segment_id"] != id || meta["retriever_from"] != "workflow" {
			t.Fatal("wrong workflow citation", ref)
		}
		return id
	}
	first := verify("penguin", "Guide", create["text"].(string))
	worker()
	const updated = "A walrus expedition starts at the harbor."
	d.json(key, "POST", url+"/update-by-text", object{"name": "Survey", "text": updated}, 200)
	d.start("worker")
	if verify("walrus", "Survey", updated) == first {
		t.Fatal("stale citation after re-indexing")
	}
	if len(lookup("penguin")) != 0 || len(workflow("penguin")) != 0 {
		t.Fatal("stale content after update")
	}
	d.service(key, "DELETE", url, nil, 204)
	d.service(key, "GET", url, nil, 404)
	if len(lookup("walrus")) != 0 || len(workflow("walrus")) != 0 {
		t.Fatal("deleted document still searchable")
	}
	d.await("durable deletion", func() bool {
		var n int
		if err := pg.QueryRow(t.Context(), `SELECT count(*) FROM document_segments WHERE document_id=$1`, doc).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0
	})
}
