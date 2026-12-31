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

func TestStoredGauss(t *testing.T) {
	u, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	backend, db := os.Getenv("VDB_TEST_DRIVER"), os.Getenv("VDB_TEST_DATABASE")
	if err != nil || u.Hostname() != "127.0.0.1" || !strings.HasPrefix(db, "dify_interop_") || backend != "opengauss" && backend != "vastbase" {
		t.Fatal("use the disposable Gauss fixture")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	v := &adapter.PGVector{Backend: backend, VectorDatabase: adapter.VectorDatabase{Host: u.Hostname(), Port: port, User: os.Getenv("VDB_TEST_USER"), Password: os.Getenv("VDB_TEST_KEY"), Database: db, Min: 1, Max: 3}}
	defer v.Close()
	ctx := t.Context()
	k := domain.Index{Backend: backend, Tenant: "local", Dataset: original, Collection: "LegacyCollection"}
	if err := v.VerifyAndPrune(ctx, domain.Index{Backend: backend, Tenant: k.Tenant, Dataset: original, Collection: "NotCreated"}, nil); err != nil {
		t.Fatal(err)
	}
	exerciseStore(t, v, k)
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: original, Document: original}, Content: "wrong", Vector: []float64{1, 0, 0}}
	if err := v.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("wrong dimension accepted")
	}
	foreign := k
	foreign.Dataset = other
	p.Dataset, p.Vector = other, []float64{1, 0}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err == nil {
		t.Fatal("foreign overwrite")
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	found, err := v.Search(ctx, k, domain.VectorQuery{Vector: p.Vector, Limit: 1})
	if err != nil || len(found) != 1 || found[0].Content != "Dify workflow" {
		t.Fatal("lost original", found, err)
	}
}
