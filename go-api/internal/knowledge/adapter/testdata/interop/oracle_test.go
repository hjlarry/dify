package interop

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredOracle(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("use run_oracle.py on a disposable schema")
	}
	store := &adapter.Oracle{DSN: strings.TrimPrefix(endpoint, "http://") + "/FREEPDB1", User: "dify", Password: os.Getenv("VDB_TEST_KEY")}
	defer store.Close()
	k := domain.Index{Tenant: "local", Backend: "oracle", Collection: "LegacyCollection", Dataset: original}
	// Open the first physical connections concurrently. The old table is
	// already populated and should be visible before any Go DDL or writes.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			hits, err := store.Search(t.Context(), k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 1})
			if err != nil || len(hits) != 1 || hits[0].Content != "old format" {
				t.Errorf("concurrent open %d %v", len(hits), err)
			}
		})
	}
	wg.Wait()
	exerciseStore(t, store, k)

	ctx := t.Context()
	k.Collection = "LongCollection"
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: original, Document: original, Node: node}, Content: strings.Repeat("业务摘要", 5000), Vector: make([]float64, 3072)}
	p.Vector[0] = 0.6
	p.Vector[1] = 0.8
	if err := store.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	bad := p
	bad.Vector = []float64{1, 0}
	if err := store.Upsert(ctx, k, []domain.Point{bad}); !errors.Is(err, domain.ErrEmbedding) {
		t.Fatal("dimension", err)
	}
	foreign := k
	foreign.Dataset = other
	bad = p
	bad.Dataset = other
	if err := store.Upsert(ctx, foreign, []domain.Point{bad}); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("ownership", err)
	}
	if err := store.Delete(ctx, foreign, []string{p.Node}); err != nil {
		t.Fatal(err)
	}
	bad = p
	bad.Node = strings.Repeat("x", 101)
	replaced := p
	replaced.Content = "must roll back"
	if err := store.Upsert(ctx, k, []domain.Point{replaced, bad}); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("partial write", err)
	}
	docs := slices.Repeat([]string{other}, 1500)
	q := domain.VectorQuery{Vector: p.Vector, Documents: append(docs, original), Limit: 1, Threshold: 0.99}
	hits, err := store.Search(ctx, k, q)
	if err != nil || len(hits) != 1 || hits[0].Content != p.Content || hits[0].Node != node || hits[0].Score != 1 {
		t.Fatal("long CLOB, positive zeros or rollback", len(hits), err)
	}
	if hits, err = store.Search(ctx, foreign, q); err != nil || len(hits) != 0 {
		t.Fatal("dataset isolation", len(hits), err)
	}
}
