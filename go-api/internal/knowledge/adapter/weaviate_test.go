package adapter

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestWeaviatePartialFailure(t *testing.T) {
	var removals atomic.Int32
	var failGraph atomic.Bool
	const id = "064a1d74-d288-403c-8318-002f58980fe8"
	const alias = "064a1d74-d288-403c-8318-002f58980fe7"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing key")
		}
		switch r.URL.Path {
		case "/v1/schema/Legacy":
			_, _ = w.Write([]byte(`{"class":"Legacy","properties":[{"name":"doc_id"},{"name":"dataset_id"}]}`))
		case "/v1/schema/Legacy/properties":
			_, _ = w.Write([]byte(`{}`))
		case "/v1/graphql":
			if failGraph.Load() {
				_, _ = w.Write([]byte(`{"errors":[{"message":"sensitive"}]}`))
				return
			}
			if err := json.NewEncoder(w).Encode(fields{"data": fields{"Get": fields{"Legacy": []fields{
				{"doc_id": id, "_additional": fields{"id": alias}},
				{"doc_id": "unrelated", "_additional": fields{"id": "064a1d74-d288-403c-8318-002f58980fe1"}},
			}}}}); err != nil {
				t.Error(err)
			}
		case "/v1/batch/objects":
			_, _ = w.Write([]byte(`[{"result":{"status":"SUCCESS"}},{"result":{"status":"FAILED","errors":[{"message":"sensitive"}]}}]`))
		case "/v1/objects/Legacy/" + alias, "/v1/objects/Legacy/" + id:
			if r.Method != "DELETE" {
				t.Error(r.Method)
			}
			removals.Add(1)
			w.WriteHeader(204)
		default:
			t.Error("unexpected path", r.URL.Path)
		}
	}))
	defer server.Close()
	ctx := t.Context()
	k := domain.Index{Backend: "weaviate", Tenant: "tenant", Dataset: "ds", Collection: "legacy"}
	s := Weaviate{Endpoint: domain.VectorEndpoint{URL: server.URL, Key: "fixture"}}
	points := []domain.Point{}
	for _, node := range []string{id, "second"} {
		points = append(points, domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: "ds", Document: "doc"}, Vector: []float64{1}})
	}
	if err := s.Upsert(ctx, k, points); !errors.Is(err, domain.ErrVectorStore) || removals.Load() != 0 {
		t.Fatal(err, removals.Load())
	}
	if err := s.Delete(ctx, k, []string{id}); err != nil || removals.Load() != 2 {
		t.Fatal(err, removals.Load())
	}
	failGraph.Store(true)
	if _, err := s.Search(ctx, k, domain.VectorQuery{Text: "strings", Limit: 2}); err == nil || strings.Contains(err.Error(), "sensitive") {
		t.Fatal(err)
	}
	k.Collection = "bad){"
	if _, err := s.Search(ctx, k, domain.VectorQuery{Text: "text", Limit: 1}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
}
