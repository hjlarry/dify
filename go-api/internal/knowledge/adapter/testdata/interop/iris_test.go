package interop

import (
	"errors"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredIRIS(t *testing.T) {
	endpoint, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	if err != nil || endpoint.Hostname() != "127.0.0.1" {
		t.Fatal("use run_iris.py on an isolated instance")
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil {
		t.Fatal(err)
	}
	store := &adapter.IRIS{Host: endpoint.Hostname(), Port: port, Namespace: "USER", User: "_SYSTEM", Password: os.Getenv("VDB_TEST_KEY"), Schema: os.Getenv("VDB_TEST_SCHEMA"), MinConnections: 1, MaxConnections: 3, TextIndex: true, Language: "en"}
	defer store.Close()
	k := domain.Index{Tenant: "local", Backend: "iris", Collection: "LegacyCollection", Dataset: original}
	exerciseStore(t, store, k)

	ctx := t.Context()
	store.TextIndex = false
	k.Collection = "RebuiltCollection"
	for _, q := range []domain.VectorQuery{{Vector: []float64{1, 0}, Limit: 67}, {Text: "current", Limit: 67}} {
		hits, err := store.Search(ctx, k, q)
		seen := map[string]bool{}
		for _, hit := range hits {
			seen[hit.Node] = true
		}
		if err != nil || len(hits) != 67 || len(seen) != 67 || !(hits[0].Score > 0) {
			t.Fatal("result pages", len(hits), len(seen), err)
		}
	}
	k.Collection = "WithoutText"
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: original, Document: original, Node: node}, Content: "Dify 10%_ " + strings.Repeat("业务摘要📖", 3400), Vector: make([]float64, 1536)}
	for i := range p.Vector {
		p.Vector[i] = float64(i+1) / 1537
	}
	otherPoint := p
	otherPoint.Node = secondary
	otherPoint.Content = "Dify 100"
	if err := store.Upsert(ctx, k, []domain.Point{p, otherPoint}); err != nil {
		t.Fatal(err)
	}
	foreign := k
	foreign.Dataset = other
	bad := p
	bad.Dataset = other
	if err := store.Upsert(ctx, foreign, []domain.Point{bad}); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal("ownership", err)
	}
	if err := store.Delete(ctx, foreign, []string{p.Node}); err != nil {
		t.Fatal(err)
	}
	replaced := p
	replaced.Content = "must roll back"
	bad = otherPoint
	bad.Node = strings.Repeat("x", 256)
	if err := store.Upsert(ctx, k, []domain.Point{replaced, bad}); err == nil {
		t.Fatal("partial write")
	}
	if hits, err := store.Search(ctx, k, domain.VectorQuery{Vector: p.Vector, Limit: 2, Threshold: 0.999}); err != nil || len(hits) != 2 {
		t.Fatal("long vector", len(hits), err)
	}
	q := domain.VectorQuery{Text: "10%_", Documents: []string{original}, Limit: 2}
	hits, err := store.Search(ctx, k, q)
	if err != nil || len(hits) != 1 || hits[0].Content != p.Content || hits[0].Node != node || hits[0].Score != 0.5 {
		t.Fatal("escaped LIKE, long CLOB or rollback", len(hits), err)
	}
	if hits, err = store.Search(ctx, foreign, q); err != nil || len(hits) != 0 {
		t.Fatal("dataset isolation", len(hits), err)
	}
}
