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

func TestStoredMatrixOne(t *testing.T) {
	exerciseMySQLVector(t, &adapter.MySQLVector{Backend: "matrixone", User: "dump"})
}

func TestStoredTiDBVector(t *testing.T) {
	exerciseMySQLVector(t, &adapter.MySQLVector{Backend: "tidb_vector", User: os.Getenv("VDB_TEST_USER"), CAFile: os.Getenv("SSL_CERT_FILE")})
}

func exerciseMySQLVector(t *testing.T, v *adapter.MySQLVector) {
	t.Helper()
	u, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	db := os.Getenv("VDB_TEST_DATABASE")
	if err != nil || u.Hostname() != "127.0.0.1" || !strings.HasPrefix(db, "dify_interop_") {
		t.Fatal("use the disposable MySQL vector fixture")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	v.Host, v.Port, v.Password, v.Database = u.Hostname(), port, os.Getenv("VDB_TEST_KEY"), db
	t.Cleanup(v.Close)
	k := domain.Index{Backend: v.Backend, Tenant: "test", Dataset: original, Collection: "LegacyCollection"}
	ctx := t.Context()
	empty := k
	empty.Collection = "NotCreated"
	if err := v.VerifyAndPrune(ctx, empty, nil); err != nil {
		t.Fatal("empty migration", err)
	}
	if err := v.Delete(ctx, empty, []string{node}); err != nil {
		t.Fatal("idempotent delete", err)
	}
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Document: other, Dataset: other}, Vector: []float64{1, 0}, Content: "conflict"}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err == nil {
		t.Fatal("duplicate ID replaced a foreign row")
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	rows, err := v.Search(ctx, k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 1})
	if err != nil || len(rows) != 1 || rows[0].Content != "Dify workflow" || rows[0].Score != 1 {
		t.Fatal(rows, err)
	}
}
