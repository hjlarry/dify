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

func TestStoredChroma(t *testing.T) {
	endpoint := os.Getenv("VDB_TEST_HTTP")
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") {
		t.Fatal("run the Chroma interop fixture on a disposable server")
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	v := adapter.Chroma{Host: u.Hostname(), Port: port, AuthProvider: "chromadb.auth.token_authn.TokenAuthClientProvider", Credentials: os.Getenv("VDB_TEST_KEY")}
	k := domain.Index{Tenant: "local", Dataset: original, Backend: "chroma", Collection: "LegacyCollection"}
	ctx := t.Context()
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: other, Document: other, Node: node}, Content: "conflict", Vector: []float64{1, 0}}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); !errors.Is(err, domain.ErrVectorRoute) {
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
