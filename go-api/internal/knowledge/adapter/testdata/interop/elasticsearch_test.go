package interop

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestStoredElasticsearch(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("run the Elasticsearch interop fixture on a disposable server")
	}
	v := adapter.Elasticsearch{Host: endpoint, User: "elastic", Password: os.Getenv("VDB_TEST_KEY"), TimeoutMS: 15000}
	k := domain.Index{Tenant: "local", Dataset: original, Backend: "elasticsearch", Collection: "LegacyCollection"}
	if os.Getenv("VDB_TEST_CSS") == "true" {
		v.HuaweiHosts = endpoint
		v.Host = ""
		k.Backend = "huawei_cloud"
		if user := os.Getenv("VDB_TEST_USER"); user != "" {
			v.User = user
		}
	}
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
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal("foreign overwrite", err)
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	rows, err := v.Search(ctx, k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 3})
	if err != nil || len(rows) != 1 || rows[0].Content != "Dify workflow" {
		t.Fatal(rows, err)
	}
}
