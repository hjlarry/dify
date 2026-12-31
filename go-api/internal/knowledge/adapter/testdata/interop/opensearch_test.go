package interop

import (
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredOpenSearch(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("run the OpenSearch interop fixture on a disposable server")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	v := adapter.OpenSearch{Host: u.Hostname(), Port: port, User: "testing", Password: os.Getenv("VDB_TEST_KEY")}
	k := domain.Index{Tenant: "local", Dataset: original, Backend: "opensearch", Collection: "LegacyCollection"}
	ctx := t.Context()
	absent := k
	absent.Collection = "not_created"
	if err := v.Delete(ctx, absent, []string{node}); err != nil {
		t.Fatal("retry after collection removal", err)
	}
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: other, Document: other, Node: node}, Content: "conflict", Vector: []float64{1, 0}}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err != nil {
		t.Fatal("isolated foreign point", err)
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	rows, err := v.Search(ctx, k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 3})
	if err != nil || len(rows) != 1 || rows[0].Content != "Dify workflow" {
		t.Fatal(rows, err)
	}
}
