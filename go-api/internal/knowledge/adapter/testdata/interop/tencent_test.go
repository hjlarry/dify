package interop

import (
	"os"
	"sync"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/keyword"
)

func TestStoredTencent(t *testing.T) {
	v := adapter.Tencent{Endpoint: os.Getenv("VDB_TEST_HTTP"), Database: "test", Username: "test", Key: "test-only", Timeout: 20 * time.Second, Shards: 1, Replicas: 2, Sparse: sync.OnceValues(func() (*keyword.TencentBM25, error) {
		return keyword.LoadTencentBM25(os.Getenv("DIFY_TEST_TENCENT_MODEL"))
	})}
	k := domain.Index{Tenant: "local", Dataset: original, Collection: "LegacyCollection", Backend: "tencent"}
	exerciseStore(t, v, k)
	ctx := t.Context()
	k.Collection = "StringCollection"
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: original, Document: original, Summary: true, Original: "chunk"}, Vector: []float64{1, 0}, Content: "中文测试 Dify"}
	if err := v.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	q := domain.VectorQuery{Vector: []float64{1, 0}, Limit: 1, Threshold: .99}
	hits, err := v.Search(ctx, k, q)
	if err != nil || len(hits) != 1 || !hits[0].Summary || hits[0].Original != "chunk" || hits[0].Score != 1 {
		t.Fatal("string metadata", hits, err)
	}
	if err = v.VerifyAndPrune(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
	k.Dataset = other
	if err = v.Delete(ctx, k, []string{node}); err == nil {
		t.Fatal("foreign delete")
	}
	p.Dataset = other
	if err = v.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("foreign overwrite")
	}
	k.Dataset = original
	p.Dataset = original
	k.Collection = "DenseCollection"
	withModel := v
	v.Sparse = nil
	if err = v.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if hits, err = withModel.Search(ctx, k, domain.VectorQuery{Text: "Dify", Limit: 3}); err != nil || len(hits) != 0 {
		t.Fatal("dense only collection", hits, err)
	}
	p.Vector = append(p.Vector, 0)
	if err = withModel.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("dimension mismatch")
	}
}
