package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestUpstashDefaultNamespace(t *testing.T) {
	ctx := t.Context()
	k := domain.Index{Backend: "upstash", Tenant: "tenant", Dataset: "own", Collection: "local"}
	q := domain.VectorQuery{Vector: []float64{1, 0}, Limit: 6, Threshold: .5, Documents: []string{"doc"}}
	point := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: "own", Node: "p", Document: "doc"}, Content: "new", Vector: q.Vector}
	var writes, deletes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" {
			t.Error("missing scoped request")
		}
		var req fields
		if r.URL.Path != "/upsert" {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
		}
		switch r.URL.Path {
		case "/query":
			if req["filter"] != "dataset_id = 'own' AND document_id IN ('doc')" || req["includeData"] != true || req["includeMetadata"] != true {
				t.Error(req)
			}
			rows := []fields{}
			for _, m := range []domain.VectorMetadata{point.VectorMetadata, {Dataset: "other", Document: "doc", Node: "p"}, {Dataset: "own", Document: "private", Node: "p"}} {
				rows = append(rows, fields{"id": "old", "metadata": m, "data": "legacy", "score": .5})
			}
			rows = append(rows, fields{"id": "old", "metadata": point.VectorMetadata, "data": "low", "score": .49})
			_ = json.NewEncoder(w).Encode(fields{"result": rows})
		case "/upsert":
			var rows []upstashRecord
			if err := json.NewDecoder(r.Body).Decode(&rows); err != nil || len(rows) != 1 || !rows[0].Metadata.Stable || rows[0].Metadata.Node != "p" || rows[0].ID == "" {
				t.Error(err, rows)
			}
			if writes.Add(1) == 1 {
				_, _ = w.Write([]byte(`{"error":"sensitive upstream detail"}`))
				return
			}
			_, _ = w.Write([]byte(`{"result":"Success"}`))
		case "/delete":
			want := "dataset_id = 'own' AND doc_id IN ('p')"
			if deletes.Add(1) == 1 {
				want += " AND HAS NOT FIELD dify_stable_id"
			}
			if req["filter"] != want || req["ids"] != nil {
				t.Error(req)
			}
			_, _ = w.Write([]byte(`{"result":{"deleted":1}}`))
		default:
			t.Error("unexpected operation", r.URL.Path)
		}
	}))
	t.Cleanup(server.Close)
	v := Upstash{Endpoint: domain.VectorEndpoint{URL: server.URL, Key: "local"}}
	if rows, err := v.Search(ctx, k, q); err != nil || len(rows) != 1 || rows[0].Content != "legacy" || rows[0].Score != .5 {
		t.Fatal(rows, err)
	}
	if err := v.Upsert(ctx, k, []domain.Point{point}); !errors.Is(err, domain.ErrVectorStore) || strings.Contains(err.Error(), "sensitive") || deletes.Load() != 0 {
		t.Fatal("unsafe failed write", err)
	}
	if err := v.Upsert(ctx, k, []domain.Point{point}); err != nil || deletes.Load() != 1 {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, k, []string{"p"}); err != nil || deletes.Load() != 2 {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, k, []string{"invalid'name"}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, k, nil); err != nil || deletes.Load() != 2 {
		t.Fatal(err)
	}
	bounded, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := v.Search(bounded, k, q); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestUpstashIncompleteInventoryCannotPrune(t *testing.T) {
	k := domain.Index{Backend: "upstash", Tenant: "tenant", Dataset: "own", Collection: "local"}
	for _, mode := range []string{"absent", "repeated", "missing", "alias", "broken", "ready"} {
		t.Run(mode, func(t *testing.T) {
			var removed atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req fields
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				if r.URL.Path == "/delete" {
					ids := req["ids"].([]any)
					if len(ids) != 1 || ids[0] != "legacy" {
						t.Error(ids)
					}
					removed.Add(1)
					_, _ = w.Write([]byte(`{"result":{"deleted":1}}`))
					return
				}
				if r.URL.Path != "/range" || req["includeMetadata"] != true {
					t.Error(r.URL.Path, req)
				}
				page := fields{"nextCursor": "", "vectors": []fields{}}
				if req["cursor"] == "0" {
					page["nextCursor"] = "next"
					page["vectors"] = []fields{{"id": "other", "metadata": fields{"dataset_id": "foreign"}}, {"id": "legacy", "metadata": fields{"dataset_id": "own", "document_id": "doc", "doc_id": "target"}}}
				} else {
					id := (upstashIndex{dataset: k.Dataset}).key("target")
					switch mode {
					case "absent":
						delete(page, "nextCursor")
					case "repeated":
						page["nextCursor"] = "next"
					case "broken":
						delete(page, "vectors")
					case "ready", "alias":
						page["vectors"] = []fields{{"id": id, "metadata": fields{"dataset_id": "own", "document_id": "doc", "doc_id": "target", "dify_stable_id": mode == "ready"}}}
					}
				}
				_ = json.NewEncoder(w).Encode(fields{"result": page})
			}))
			t.Cleanup(server.Close)
			v := Upstash{Endpoint: domain.VectorEndpoint{URL: server.URL, Key: "local"}}
			err := v.VerifyAndPrune(t.Context(), k, []string{"target"})
			if mode == "ready" {
				if err != nil || removed.Load() != 1 {
					t.Fatal(err, removed.Load())
				}
			} else if !errors.Is(err, domain.ErrVectorStore) || removed.Load() != 0 {
				t.Fatal("unsafe prune", err, removed.Load())
			}
		})
	}
}
