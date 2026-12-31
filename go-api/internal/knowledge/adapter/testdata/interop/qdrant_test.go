package interop

import (
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

const original = "be1e2578-8f6c-432e-a173-cb23ad673c49"
const other = "710ad61c-6c3b-4e2c-9bea-bb723c3e8d70"
const node = "064a1d74-d288-403c-8318-002f58980fe8"
const secondary = "ce9c040d-ccc6-4566-8081-61f025d49516"

func exerciseStore(t *testing.T, store domain.MigrationIndex, k domain.Index) {
	exerciseMigration(t, store, k)
	t.Helper()
	ctx := t.Context()
	query := domain.VectorQuery{Vector: []float64{1, 0}, Limit: 4}
	found, err := store.Search(ctx, k, query)
	if err != nil || len(found) != 1 || found[0].Node != node || found[0].Content != "old format" {
		t.Fatal("legacy read", found, err)
	}
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Hash: "hash", Dataset: k.Dataset, Document: original, Type: "text"}, Content: "Dify workflow", Vector: []float64{1, 0}}
	r := domain.Point{VectorMetadata: domain.VectorMetadata{Node: secondary, Hash: "two", Dataset: k.Dataset, Document: other, Type: "text"}, Content: "Dify knowledge", Vector: []float64{.6, .8}}
	for range 2 {
		if err = store.Upsert(ctx, k, []domain.Point{p, r}); err != nil {
			t.Fatal("upsert", err)
		}
	}
	found, err = store.Search(ctx, k, query)
	semanticOnly := k.Backend == "vikingdb" || k.Backend == "tidb_vector" || k.Backend == "upstash" || k.Backend == "chroma" || k.Backend == "relyt" || k.Backend == "pgvecto-rs"
	minScore := .599
	if k.Backend == "chroma" || k.Backend == "relyt" {
		minScore = .199
	}
	if k.Backend == "matrixone" || k.Backend == "oceanbase" {
		// Both drivers default to 1/(1+L2 distance).
		minScore = .5278
	}
	if k.Backend == "opensearch" || k.Backend == "lindorm" {
		// L2 score is 1/(1+squared distance), here 1/1.8.
		minScore = .555
	}
	if err != nil || len(found) != 2 || found[0].Content != p.Content || found[1].Node != secondary || found[1].Score < minScore {
		t.Fatal("search", found, err)
	}
	if minScore == .199 && found[1].Score > .201 {
		t.Fatal("wrong L2 score", found[1].Score)
	}
	query.Documents = []string{other}
	query.Limit = 1
	found, err = store.Search(ctx, k, query)
	if err != nil || len(found) != 1 || found[0].Node != secondary {
		t.Fatal("filtered", found, err)
	}
	query.Threshold = .8
	if k.Backend == "clickzetta" {
		// Cosine similarity of 0.6 becomes 1 - (1-0.6)/2.
		query.Threshold = .81
	}
	if k.Backend == "elasticsearch" || k.Backend == "huawei_cloud" {
		// Elasticsearch returns (1 + cosine) / 2 for dense vectors.
		query.Threshold = .81
	}
	if got, e := store.Search(ctx, k, query); e != nil || len(got) != 0 {
		t.Fatal("threshold", got, e)
	}
	if semanticOnly {
		if got, e := store.Search(ctx, k, domain.VectorQuery{Text: "Dify", Limit: 2}); e != nil || len(got) > 0 {
			t.Fatal("unexpected text hits", got, e)
		}
	} else {
		text := "workflow knowledge"
		if k.Backend == "clickzetta" || k.Backend == "couchbase" || k.Backend == "pgvector" || k.Backend == "opengauss" || k.Backend == "vastbase" || k.Backend == "hologres" || k.Backend == "matrixone" || k.Backend == "oceanbase" || k.Backend == "iris" {
			text = "Dify"
		} // Use a shared term for engines with field-specific or all-term queries.
		found, err = store.Search(ctx, k, domain.VectorQuery{Text: text, Limit: 2})
		if err != nil || len(found) != 2 {
			t.Fatal("full text", found, err)
		}
		if k.Backend == "couchbase" {
			// In the old query string only the first term is scoped to text.
			hits, e := store.Search(ctx, k, domain.VectorQuery{Text: "workflow knowledge", Limit: 2})
			if e != nil || len(hits) != 1 || hits[0].Node != node {
				t.Fatal("field-qualified query", hits, e)
			}
		}
		found, err = store.Search(ctx, k, domain.VectorQuery{Text: "Dify", Documents: []string{original}, Limit: 2})
		if err != nil || len(found) != 1 || found[0].Node != node {
			t.Fatal("filtered text", found, err)
		}
	}
	for range 2 {
		if err = store.Delete(ctx, k, []string{secondary}); err != nil {
			t.Fatal("delete", err)
		}
	}
	k.Collection = "NewCollection"
	if k.Lindorm.Shared {
		// Logical collections can share a shard and therefore share its _id namespace.
		p.Node = secondary
	}
	if err = store.Upsert(ctx, k, []domain.Point{p}); err != nil {
		t.Fatal("create", err)
	}
	probe := domain.VectorQuery{Text: "Dify", Limit: 1}
	if semanticOnly {
		probe = domain.VectorQuery{Vector: []float64{1, 0}, Limit: 1}
	}
	found, err = store.Search(ctx, k, probe)
	if err != nil || len(found) != 1 || found[0].Node != p.Node {
		t.Fatal("new collection search", found, err)
	}
}

// The local runner provisions private loopback storage populated with the Python SDK.
func TestStoredQdrant(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("run qdrant.py with an isolated server")
	}
	store := adapter.Qdrant{Endpoint: domain.VectorEndpoint{URL: endpoint, Key: os.Getenv("VDB_TEST_KEY")}}
	k := domain.Index{Tenant: "local", Backend: "qdrant", Collection: "LegacyCollection", Dataset: original}
	exerciseStore(t, store, k)
	k.Dataset = other
	got, err := store.Search(t.Context(), k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 4})
	if err != nil || len(got) != 1 || got[0].Node != secondary || got[0].Content != "old format" {
		t.Fatal("foreign group changed", got, err)
	}
	if err := store.Delete(t.Context(), k, []string{secondary}); err != nil {
		t.Fatal(err)
	}
}
