package interop

import (
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStoredLindorm(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("use disposable loopback Lindorm")
	}
	v := adapter.Elasticsearch{Host: endpoint, User: os.Getenv("VDB_TEST_USER"), Password: os.Getenv("VDB_TEST_KEY"), TimeoutMS: 30000, LindormTimeout: 3 * time.Second}
	k := domain.Index{Tenant: "local", Dataset: original, Backend: "lindorm", Collection: "LegacyCollection", Pinned: true, Lindorm: domain.LindormLayout{Shared: os.Getenv("VDB_TEST_UGC") == "true", Dimension: 2, Method: "hnsw", Distance: "l2"}}
	exerciseStore(t, v, k)
	if err := v.VerifyAndPrune(t.Context(), k, []string{node}); err != nil {
		t.Fatal(err)
	}
	foreign := k
	foreign.Dataset = other
	if err := v.Delete(t.Context(), foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	if err := v.VerifyAndPrune(t.Context(), k, []string{node}); err != nil {
		t.Fatal(err)
	}
}
