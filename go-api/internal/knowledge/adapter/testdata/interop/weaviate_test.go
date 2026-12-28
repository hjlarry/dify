package interop

import (
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredWeaviate(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("use run_weaviate.py with an isolated server")
	}
	store := adapter.Weaviate{Endpoint: domain.VectorEndpoint{URL: endpoint, Key: os.Getenv("VDB_TEST_KEY")}}
	k := domain.Index{Tenant: "local", Backend: "weaviate", Collection: "LegacyCollection", Dataset: original}
	exerciseStore(t, store, k)
	k.Collection = "UnnamedLegacy"
	ctx := t.Context()
	if err := store.Delete(ctx, k, []string{node}); err != nil {
		t.Fatal("legacy delete", err)
	}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: secondary, Document: other, Dataset: k.Dataset, Type: "text"}, Vector: []float64{0, 1}, Content: "plain"}
	if err := store.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal("unnamed upsert", err)
	}
	if got, err := store.Search(ctx, k, domain.VectorQuery{Vector: p.Vector, Limit: 3}); err != nil || len(got) != 1 || got[0].Content != "plain" {
		t.Fatal("unnamed search", got, err)
	}
}
