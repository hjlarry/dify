package interop

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"os"
	"testing"
	"time"
)

type couchProbe struct {
	*adapter.Couchbase
	want map[string]int
}

func (p couchProbe) Upsert(ctx context.Context, k domain.Index, points []domain.Point) error {
	if err := p.Couchbase.Upsert(ctx, k, points); err != nil {
		return err
	}
	p.want[k.Collection] = len(points)
	return nil
}

func (p couchProbe) Search(ctx context.Context, k domain.Index, q domain.VectorQuery) ([]domain.Point, error) {
	want := min(q.Limit, max(1, p.want[k.Collection]))
	if len(q.Documents) > 0 || q.Text == "workflow knowledge" {
		want = 1
	}
	deadline := time.Now().Add(18 * time.Second)
	for {
		rows, e := p.Couchbase.Search(ctx, k, q)
		if e == nil && (len(rows) >= want || q.Threshold > 0) || time.Now().After(deadline) {
			return rows, e
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
func TestStoredCouchbase(t *testing.T) {
	v := &adapter.Couchbase{ConnectionString: os.Getenv("VDB_TEST_COUCHBASE"), User: os.Getenv("VDB_TEST_USER"), Password: os.Getenv("VDB_TEST_KEY"), Scope: os.Getenv("VDB_TEST_SCOPE"), Bucket: os.Getenv("VDB_TEST_BUCKET")}
	defer v.Close()
	k := domain.Index{Tenant: "local", Dataset: original, Backend: "couchbase", Collection: "LegacyCollection"}
	exerciseStore(t, couchProbe{v, map[string]int{}}, k)
	wrong := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: k.Dataset, Document: original, Node: node}, Content: "bad", Vector: []float64{1, 0, 0}}
	if v.Upsert(t.Context(), k, []domain.Point{wrong}) == nil {
		t.Fatal("accepted vector not covered by existing index")
	}
	foreign := k
	foreign.Dataset = other
	wrong.Vector = []float64{1, 0}
	wrong.Dataset = other
	if v.Upsert(t.Context(), foreign, []domain.Point{wrong}) == nil {
		t.Fatal("foreign key overwritten")
	}
	if e := v.Delete(t.Context(), foreign, []string{node}); e != nil {
		t.Fatal(e)
	}
}
