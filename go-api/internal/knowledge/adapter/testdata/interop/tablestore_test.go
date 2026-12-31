package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"math"
	"os"
	"testing"
)

func TestStoredTableStore(t *testing.T) {
	v := adapter.TableStore{Endpoint: os.Getenv("VDB_TEST_HTTP"), Instance: "test-instance", KeyID: "test-id", Secret: "test-secret"}
	k := domain.Index{Tenant: "local", Backend: "tablestore", Collection: "LegacyCollection", Dataset: original}
	exerciseStore(t, v, k)
	ctx := t.Context()
	for _, limit := range []int{71, 72} {
		if _, err := v.Search(ctx, k, domain.VectorQuery{Text: "Dify", Limit: limit}); err == nil {
			t.Fatal("partial results accepted", limit)
		}
	}
	foreign := k
	foreign.Dataset = other
	if v.Delete(ctx, foreign, []string{node}) == nil {
		t.Fatal("cross dataset delete")
	}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: other, Document: original}, Vector: []float64{1, 0}}
	if v.Upsert(ctx, foreign, []domain.Point{p}) == nil {
		t.Fatal("cross dataset write")
	}
	p.Dataset = original
	p.Vector = append(p.Vector, 0)
	if v.Upsert(ctx, k, []domain.Point{p}) == nil {
		t.Fatal("wrong dimension")
	}
	q := domain.VectorQuery{Text: "Dify", Limit: 2, Threshold: .4}
	for _, on := range []bool{false, true} {
		v.Normalize = on
		hits, err := v.Search(ctx, k, q)
		if err != nil || len(hits) != 1 || hits[0].Content != "Dify workflow" {
			t.Fatal("full text", hits, err)
		}
		want := 0.0
		if on {
			want = 1 - math.Exp(-.75)
		}
		if hits[0].Score != want {
			t.Fatal(hits[0].Score, want)
		}
	}
	q.Threshold = 1 - math.Exp(-.75)
	if hits, err := v.Search(ctx, k, q); err != nil || len(hits) > 0 {
		t.Fatal("equal threshold", hits, err)
	}
}
