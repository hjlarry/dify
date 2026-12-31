package interop

import (
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredUpstash(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("use the loopback Upstash fixture")
	}
	v := adapter.Upstash{Endpoint: domain.VectorEndpoint{URL: endpoint, Key: os.Getenv("VDB_TEST_KEY")}}
	k := domain.Index{Backend: "upstash", Tenant: "test", Collection: "legacycollection", Dataset: original}
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	ctx := t.Context()
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: other, Document: original}, Vector: []float64{1, 0}, Content: "other dataset"}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	if err := v.VerifyAndPrune(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
}
