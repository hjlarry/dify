package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/url"
	"os"
	"strconv"
	"testing"
)

func TestStoredMyScale(t *testing.T) {
	u, e := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	if e != nil || u.Hostname() != "127.0.0.1" {
		t.Fatal("loopback required")
	}
	port, _ := strconv.Atoi(u.Port())
	v := adapter.MyScale{Host: u.Hostname(), Port: port, User: os.Getenv("VDB_TEST_USER"), Password: os.Getenv("VDB_TEST_KEY"), Database: os.Getenv("VDB_TEST_DATABASE")}
	k := domain.Index{Tenant: "local", Dataset: original, Collection: "LegacyCollection", Backend: "myscale"}
	exerciseStore(t, v, k)
	ctx := t.Context()
	bad := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: k.Dataset, Document: original}, Content: "bad", Vector: []float64{1, 2, 3}}
	if v.Upsert(ctx, k, []domain.Point{bad}) == nil {
		t.Fatal("wrong dimension accepted")
	}
	if e = v.VerifyAndPrune(ctx, k, []string{node}); e != nil {
		t.Fatal(e)
	}
}
