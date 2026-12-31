package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/clickzetta"
	"math"
	"os"
	"testing"
)

func TestStoredClickZetta(t *testing.T) {
	const user = "local"
	cfg := clickzetta.Config{UserName: user, Password: "test-only", Instance: user, Service: os.Getenv("VDB_TEST_HTTP"), Workspace: "demo", VirtualCluster: "dev", Schema: "lab"}
	v := &adapter.ClickZetta{Config: cfg, Metric: "cosine_distance", BatchSize: 100, Inverted: true, Analyzer: "chinese", Mode: "smart"}
	k := domain.Index{Backend: "clickzetta", Tenant: "local", Collection: "LegacyCollection", Dataset: original}
	defer v.Close()
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	if err := v.Upsert(t.Context(), foreign, []domain.Point{{VectorMetadata: domain.VectorMetadata{Dataset: other, Node: node, Document: other}, Vector: []float64{1, 0}, Content: "other"}}); err == nil {
		t.Fatal("cross-dataset primary key conflict acknowledged")
	}
	q := domain.VectorQuery{Vector: []float64{.6, .8}, Limit: 2}
	for _, c := range []struct {
		metric string
		score  float64
	}{{"cosine_distance", .8}, {"l2_distance", 1 / (1 + math.Sqrt(.8))}} {
		v.Metric = c.metric
		got, err := v.Search(t.Context(), k, q)
		if err != nil || len(got) != 1 || math.Abs(got[0].Score-c.score) > 1e-6 {
			t.Fatal(got, err)
		}
	}
	v.Inverted = false
	got, err := v.Search(t.Context(), k, domain.VectorQuery{Text: "work", Limit: 1})
	if err != nil || len(got) != 1 || got[0].Content != "Dify workflow" {
		t.Fatal(got, err)
	}
}
