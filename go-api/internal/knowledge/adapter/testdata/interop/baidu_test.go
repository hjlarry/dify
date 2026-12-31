package interop

import (
	"os"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredBaidu(t *testing.T) {
	v := adapter.Baidu{Endpoint: os.Getenv("VDB_TEST_HTTP"), Account: "test", APIKey: "test-only", Database: "test", Timeout: 10 * time.Second, CreateTimeout: 10 * time.Second, Shards: 1, Replicas: 3, Increment: 500, Ratio: 0.05}
	k := domain.Index{Backend: "baidu", Tenant: "local", Dataset: original, Collection: "LegacyCollection"}
	exerciseStore(t, v, k)
	ctx := t.Context()
	foreign := k
	foreign.Dataset = other
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: other, Node: node, Document: original}, Vector: []float64{1, 0}}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err == nil {
		t.Fatal("overwrote another dataset")
	}
	p.Dataset = original
	p.Vector = append(p.Vector, 0)
	if err := v.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("incorrect vector width")
	}
	if err := v.VerifyAndPrune(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
}
