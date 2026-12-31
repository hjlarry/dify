package interop

import (
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredMilvus(t *testing.T) {
	uri := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(uri, "http://127.0.0.1:") {
		t.Fatal("run the Milvus interop fixture on a disposable server")
	}
	store := adapter.Milvus{URI: uri, Token: os.Getenv("VDB_TEST_KEY"), Hybrid: true, Analyzer: `{"type":"standard"}`}
	k := domain.Index{Backend: "milvus", Tenant: "local", Dataset: original, Collection: "LegacyCollection"}
	ctx := t.Context()
	if err := store.Delete(ctx, domain.Index{Backend: "milvus", Dataset: original, Collection: "MissingCollection"}, []string{node}); err != nil {
		t.Fatal(err)
	}
	exerciseStore(t, store, k)
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: other, Document: other, Node: node}, Content: "unrelated", Vector: []float64{1, 0}}
	if err := store.Upsert(ctx, foreign, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	if err := store.VerifyAndPrune(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
	store.Hybrid = false
	k.Collection = "DenseCollection"
	k.Dataset = other
	if err := store.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	store.Hybrid = true
	if hits, err := store.Search(ctx, k, domain.VectorQuery{Text: "unrelated", Limit: 2}); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	if hits, err := store.Search(ctx, k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 2}); err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
}
