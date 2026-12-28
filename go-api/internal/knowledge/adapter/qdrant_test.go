package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestQdrantSelection(t *testing.T) {
	ctx := t.Context()
	k := domain.Index{Backend: "qdrant", Tenant: "workspace", Dataset: "ds", Collection: "Bound"}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("api-key") != "fixture" {
			t.Error("missing credentials")
		}
		var body fields
		if r.Method != "GET" && json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("missing body")
		}
		result := any(fields{"status": "completed"})
		switch r.URL.Path {
		case "/collections/Bound":
			result = fields{"config": fields{"params": fields{"vectors": fields{"size": 2}}}}
		case "/collections/Bound/index":
		case "/collections/Bound/points":
			point := body["points"].([]any)[0].(fields)
			payload := point["payload"].(fields)
			if point["id"] != "cba900ca-fa86-5d07-bd2c-d55d78289c04" || payload["group_id"] != "ds" || payload["metadata"].(fields)["doc_id"] != "test" {
				t.Error(point)
			}
		case "/collections/Bound/points/search", "/collections/Bound/points/scroll":
			filter := fmt.Sprint(body["filter"])
			if !strings.Contains(filter, "group_id") || !strings.Contains(filter, "metadata.document_id") {
				t.Error(filter)
			}
			point := func(id, group, document string, score float64) fields {
				return fields{"payload": fields{"metadata": fields{"doc_id": id, "document_id": document}, "group_id": group}, "score": score}
			}
			if strings.HasSuffix(r.URL.Path, "search") {
				result = []fields{point("bad", "other", "doc", 1), point("b", "ds", "other", .8), point("low", "ds", "doc", .4), point("a", "ds", "doc", .7)}
			} else {
				id := "b"
				if strings.Contains(filter, "first") {
					id = "a"
				}
				result = fields{"points": []fields{point("common", "ds", "doc", 0), point(id, "ds", "doc", 0), point("tail", "ds", "doc", 0)}}
			}
		case "/collections/Bound/points/delete":
			filter := fmt.Sprint(body["filter"])
			if !strings.Contains(filter, "group_id") || !strings.Contains(filter, "metadata.doc_id") {
				t.Error(filter)
			}
		default:
			t.Error(r.URL.Path)
		}
		json.NewEncoder(w).Encode(fields{"status": "ok", "result": result})
	}))
	defer server.Close()
	v := Qdrant{Endpoint: domain.VectorEndpoint{URL: server.URL, Key: "fixture"}}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: "test", Dataset: "ds", Document: "doc"}, Vector: []float64{1, 0}}
	if err := v.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	q := domain.VectorQuery{Documents: []string{"doc"}, Limit: 3, Vector: []float64{1, 0}, Threshold: .5}
	hits, err := v.Search(ctx, k, q)
	if err != nil || len(hits) != 1 || hits[0].Node != "a" {
		t.Fatal(err, hits)
	}
	q.Vector = nil
	q.Text = "first first second"
	hits, err = v.Search(ctx, k, q)
	if err != nil || len(hits) != 3 || hits[0].Node != "common" || hits[1].Node != "b" || hits[2].Node != "a" {
		t.Fatal(err, hits)
	}
	if err = v.Delete(ctx, k, []string{"test"}); err != nil {
		t.Fatal(err)
	}
	before := calls.Load()
	q.Documents = []string{}
	if hits, err = v.Search(ctx, k, q); err != nil || len(hits) != 0 || calls.Load() != before {
		t.Fatal(err, hits)
	}
	k.Collection = "../non-collection"
	if err = v.Delete(ctx, k, []string{"test"}); !errors.Is(err, domain.ErrVectorRoute) || calls.Load() != before {
		t.Fatal(err)
	}
}

func TestTiDBBoundQdrant(t *testing.T) {
	ctx := t.Context()
	k := domain.Index{Backend: "tidb_on_qdrant", Tenant: "workspace", Dataset: "ds", Collection: "Dedicated"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("api-key") != "account:test" {
			t.Error("wrong binding")
		}
		result := any(true)
		if r.URL.Path == "/collections/Dedicated/points" {
			var body fields
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["points"].([]any)[0].(fields)["id"] != "raw" {
				t.Error(body)
			}
		} else if r.URL.Path == "/collections/Dedicated" {
			result = fields{}
		}
		json.NewEncoder(w).Encode(fields{"status": "ok", "result": result})
	}))
	defer server.Close()
	v := Qdrant{TenantBinding: func(ctx context.Context, tenant string, allocate bool) (domain.VectorEndpoint, error) {
		if tenant != "workspace" {
			return domain.VectorEndpoint{}, domain.ErrMissing
		}
		return domain.VectorEndpoint{URL: server.URL, Key: "account:test"}, nil
	}}
	point := domain.Point{VectorMetadata: domain.VectorMetadata{Node: "raw", Document: "doc", Dataset: "ds"}, Vector: []float64{1}}
	if err := v.Upsert(ctx, k, []domain.Point{point}); err != nil {
		t.Fatal(err)
	}
	k.Tenant = "unbound"
	if err := v.Delete(ctx, k, []string{"raw"}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}
