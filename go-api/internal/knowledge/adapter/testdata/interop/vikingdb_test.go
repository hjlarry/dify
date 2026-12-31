package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/url"
	"os"
	"testing"
	"time"
)

func TestStoredVikingDB(t *testing.T) {
	u, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	if err != nil {
		t.Fatal(err)
	}
	v := adapter.VikingDB{Host: u.Host, Scheme: u.Scheme, Region: "cn-shanghai", AccessKey: "local", Secret: "test-only", ConnectTimeout: 2 * time.Second, SocketTimeout: 10 * time.Second}
	k := domain.Index{Tenant: "local", Backend: "vikingdb", Dataset: original, Collection: "LegacyCollection"}
	exerciseStore(t, v, k)
	ctx := t.Context()
	foreign := k
	foreign.Dataset = other
	if err = v.Delete(ctx, foreign, []string{node}); err == nil {
		t.Fatal("foreign deletion")
	}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: other, Document: original}, Vector: []float64{1, 0}}
	if err = v.Upsert(ctx, foreign, []domain.Point{p}); err == nil {
		t.Fatal("foreign update")
	}
	p.Dataset = original
	p.Vector = append(p.Vector, 0)
	if err = v.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("dimension mismatch")
	}
	if err = v.VerifyAndPrune(ctx, k, []string{node}); err != nil {
		t.Fatal(err)
	}
}
