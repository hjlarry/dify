package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"os"
	"strconv"
	"testing"
)

func TestStoredPGVectoRS(t *testing.T) {
	backend := os.Getenv("VDB_TEST_DRIVER")
	port, err := strconv.Atoi(os.Getenv("VDB_TEST_PORT"))
	if err != nil || backend != "pgvecto-rs" && backend != "relyt" {
		t.Fatal("run the vectors fixture on a disposable database")
	}
	v := &adapter.PGVectoRS{Relyt: backend == "relyt", VectorDatabase: adapter.VectorDatabase{Host: "127.0.0.1", Port: port, User: "postgres", Database: os.Getenv("VDB_TEST_DATABASE"), Password: os.Getenv("VDB_TEST_KEY"), Min: 1, Max: 3}}
	defer v.Close()
	ctx := t.Context()
	k := domain.Index{Tenant: "local", Dataset: original, Collection: "LegacyCollection", Backend: backend}
	exerciseStore(t, v, k)
	// A rejected replacement must leave the existing row untouched.
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: original, Document: original, Node: node}, Vector: []float64{0, 0, 1}, Content: "invalid dimension"}
	if err := v.Upsert(ctx, k, []domain.Point{p}); err == nil {
		t.Fatal("wrong dimension accepted")
	}
	foreign := k
	foreign.Dataset = other
	p.Vector, p.Dataset = []float64{1, 0}, other
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	got, err := v.Search(ctx, k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 4})
	if err != nil || len(got) != 1 || got[0].Content != "Dify workflow" {
		t.Fatal(got, err)
	}
}
