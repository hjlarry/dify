package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestStoredAnalyticSQL(t *testing.T) {
	u, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	schema := os.Getenv("VDB_TEST_SCHEMA")
	if err != nil || u.Hostname() != "127.0.0.1" || !strings.HasPrefix(schema, "dify_interop_") {
		t.Fatal("use the disposable AnalyticDB fixture")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	v := &adapter.AnalyticSQL{VectorDatabase: adapter.VectorDatabase{Host: u.Hostname(), Port: port, User: os.Getenv("VDB_TEST_USER"), Password: os.Getenv("VDB_TEST_KEY"), Database: "knowledgebase", Min: 1, Max: 3}, Namespace: schema}
	defer v.Close()
	k := domain.Index{Backend: "analyticdb", Tenant: "local", Dataset: original, Collection: "LegacyCollection"}
	exerciseStore(t, v, k)
	ctx := t.Context()
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: other, Document: other}, Content: "unrelated", Vector: []float64{1, 0}}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	rows, err := v.Search(ctx, k, domain.VectorQuery{Vector: p.Vector, Limit: 3})
	if err != nil || len(rows) != 1 || rows[0].Content != "Dify workflow" {
		t.Fatal(rows, err)
	}
}
