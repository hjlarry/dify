package adapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestLegacyElasticWrites(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "account" || p != "local" {
			t.Error("missing credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET /vector_index_node/_mapping":
			_, _ = fmt.Fprint(w, `{"vector_index_node":{"mappings":{"properties":{"page_content":{"type":"text"},"vector":{"type":"dense_vector","dims":2,"index":true,"similarity":"cosine"}}}}}`)
		case "POST /vector_index_node/_mget":
			_, _ = fmt.Fprint(w, `{"docs":[{"_index":"vector_index_node","_id":"a","found":true,"_seq_no":0,"_primary_term":3,"_source":{"metadata":{"dataset_id":"ds","doc_id":"a","document_id":"d"}}},{"_index":"vector_index_node","_id":"b","found":false}]}`)
		case "POST /_bulk":
			if r.URL.Query().Get("refresh") != "wait_for" || r.Header.Get("Content-Type") != "application/x-ndjson" {
				t.Error("unsafe bulk settings")
			}
			dec := json.NewDecoder(r.Body)
			for i, action := range []string{"index", "create"} {
				var header map[string]fields
				var body fields
				if dec.Decode(&header) != nil || dec.Decode(&body) != nil {
					t.Error("invalid ndjson")
					return
				}
				meta := header[action]
				if meta["_index"] != "vector_index_node" || meta["_id"] != []string{"a", "b"}[i] || body["page_content"] != "hello" {
					t.Error("invalid point")
				}
				if i == 0 && (meta["if_seq_no"] != float64(0) || meta["if_primary_term"] != float64(3)) {
					t.Error("unconditional overwrite")
				}
			}
			switch calls.Add(1) {
			case 1:
				_, _ = fmt.Fprint(w, `{"items":[{"index":{"_id":"a","status":200}},{"create":{"_id":"b","status":409,"error":"conflict"}}]}`)
			case 2:
				_, _ = fmt.Fprint(w, `{"items":[{"index":{"_id":"a","status":200}},{"index":{"_id":"b","status":201}}]}`)
			default:
				_, _ = fmt.Fprint(w, `{"items":[{"index":{"_id":"a","status":200}},{"create":{"_id":"b","status":201}}]}`)
			}
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	v := Elasticsearch{Host: server.URL, User: "account", Password: "local"}
	k := domain.Index{Backend: "elasticsearch", Collection: "Vector_index_Node", Tenant: "t", Dataset: "ds"}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: "ds", Node: "a", Document: "d"}, Content: "hello", Vector: []float64{1, 0}}
	second := p
	second.Node = "b"
	for _, want := range []error{domain.ErrVectorStore, domain.ErrVectorStore, nil} {
		if err := v.Upsert(t.Context(), k, []domain.Point{p, second}); !errors.Is(err, want) {
			t.Fatal(want, err)
		}
	}
	p.Vector = []float64{1, 2, 3}
	if err := v.Upsert(t.Context(), k, []domain.Point{p}); !errors.Is(err, domain.ErrEmbedding) {
		t.Fatal(err)
	}
	k.Collection = "_all"
	if err := v.Delete(t.Context(), k, []string{"a"}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}

func TestLegacyElasticReads(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/_mget") {
			_, _ = fmt.Fprint(w, `{"docs":[{"_id":"x","_index":"old","error":{"type":"index_not_found_exception"}},{"_id":"y","_index":"old","found":false}]}`)
			return
		}
		var query struct {
			Knn struct {
				K          int
				Candidates int `json:"num_candidates"`
				Filter     []fields
			}
		}
		if json.NewDecoder(r.Body).Decode(&query) != nil || query.Knn.K != 3 || query.Knn.Candidates != 5 || len(query.Knn.Filter) != 2 {
			t.Error("missing candidate or owner/document limits")
		}
		switch calls.Add(1) {
		case 1:
			_, _ = fmt.Fprint(w, `{"_shards":{"failed":1},"hits":{"hits":[]}}`)
		case 2:
			_, _ = fmt.Fprint(w, `{"timed_out":true,"hits":{"hits":[]}}`)
		default:
			_, _ = fmt.Fprint(w, `{"hits":{"hits":[
   {"_id":"x","_score":1,"_source":{"metadata":{"doc_id":"x","document_id":"d","dataset_id":"foreign"}}},
   {"_id":"y","_score":1,"_source":{"metadata":{"doc_id":"y","document_id":"other","dataset_id":"own"}}},
   {"_id":"z","_score":0.8,"_source":{"metadata":{"doc_id":"z","document_id":"d","dataset_id":"own"},"page_content":"retained","vector":[0.6,0.8]}}
  ]}}`)
		}
	}))
	defer server.Close()
	v := Elasticsearch{Host: server.URL, User: "account", Password: "local"}
	k := domain.Index{Backend: "elasticsearch", Tenant: "local", Dataset: "own", Collection: "Old"}
	q := domain.VectorQuery{Vector: []float64{1, 0}, Threshold: .8, Documents: []string{"d"}, Limit: 3}
	for range 2 {
		if _, err := v.Search(t.Context(), k, q); !errors.Is(err, domain.ErrVectorStore) {
			t.Fatal("accepted partial result", err)
		}
	}
	got, err := v.Search(t.Context(), k, q)
	if err != nil || len(got) != 1 || got[0].Content != "retained" || got[0].Score != .8 {
		t.Fatal(got, err)
	}
	if err := v.Delete(t.Context(), k, []string{"x", "y"}); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("accepted mixed lookup", err)
	}
}

func TestLindormSelection(t *testing.T) {
	node := "node"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ugc_index_2_flat_innerproduct/_search" || r.URL.Query().Get("routing") != "vector_old" || r.URL.Query().Get("timeout") != "1500ms" {
			t.Error(r.URL)
		}
		var req fields
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("malformed query")
		}
		if domain.Child(domain.Child(req["ext"])["lvector"])["filter_type"] != "pre_filter" {
			t.Error(req)
		}
		knn := domain.Child(domain.Child(domain.Child(req["query"])["knn"])["vector"])
		b, _ := json.Marshal(knn["filter"])
		for _, want := range []string{"metadata.dataset_id.keyword", "metadata.document_id.keyword", "routing_field.keyword", "vector_old", "document"} {
			if !strings.Contains(string(b), want) {
				t.Error(string(b))
			}
		}
		_, _ = fmt.Fprint(w, `{"hits":{"hits":[
 {"_id":"node","_score":0.9,"_source":{"routing_field":"vector_old","metadata":{"dataset_id":"ds","document_id":"document","doc_id":"node"}}},
 {"_id":"bad","_score":0.95,"_source":{"routing_field":"other","metadata":{"dataset_id":"ds","document_id":"document","doc_id":"bad"}}}
 ]}}`)
	}))
	defer server.Close()
	v := Elasticsearch{Host: server.URL, User: "account", Password: "private", LindormTimeout: 1500 * time.Millisecond}
	k := domain.Index{Tenant: "tenant", Dataset: "ds", Pinned: true, Collection: "Vector_Old", Backend: "lindorm", Lindorm: domain.LindormLayout{Shared: true, Dimension: 2, Distance: "innerproduct", Method: "flat"}}
	c, err := v.legacy(k)
	if err != nil {
		t.Fatal(err)
	}
	schema := c.mapping("lindorm", 2)
	idx := domain.Child(domain.Child(schema["settings"])["index"])
	props := domain.Child(domain.Child(schema["mappings"])["properties"])
	method := domain.Child(domain.Child(props["vector"])["method"])
	if idx["knn_routing"] != true || method["engine"] != "lvector" || method["space_type"] != "innerproduct" || method["name"] != "flat" {
		t.Fatal(schema)
	}
	found, err := v.Search(t.Context(), k, domain.VectorQuery{Limit: 2, Vector: []float64{1, 0}, Documents: []string{"document"}})
	if err != nil || len(found) != 1 || found[0].Node != node {
		t.Fatal(err, found)
	}
	k.Lindorm.Dimension = 0
	if _, err = v.legacy(k); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}
