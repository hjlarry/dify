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

func TestStoredHologres(t *testing.T) {
	u, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	schema := os.Getenv("VDB_TEST_SCHEMA")
	if err != nil || u.Hostname() != "127.0.0.1" || !strings.HasPrefix(schema, "dify_interop_") {
		t.Fatal("use the disposable Hologres fixture")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	v := &adapter.Hologres{VectorDatabase: adapter.VectorDatabase{Host: u.Hostname(), Port: port, User: os.Getenv("VDB_TEST_USER"), Password: os.Getenv("VDB_TEST_KEY"), Database: os.Getenv("VDB_TEST_DATABASE"), Schema: schema, Min: 1, Max: 3}, Tokenizer: "jieba", Distance: "Cosine", Quantization: "rabitq", MaxDegree: 64, EFConstruction: 400}
	defer v.Close()
	ctx := t.Context()
	k := domain.Index{Backend: "hologres", Tenant: "local", Dataset: original, Collection: "NotCreated"}
	if err := v.VerifyAndPrune(ctx, k, nil); err != nil {
		t.Fatal(err)
	}
	if rows, err := v.Search(ctx, k, domain.VectorQuery{Vector: []float64{1, 0}, Limit: 1}); err != nil || len(rows) > 0 {
		t.Fatal(rows, err)
	}
	k.Collection = "LegacyCollection"
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Dataset: other, Document: other}, Vector: []float64{1, 0}, Content: "foreign"}
	if err := v.Upsert(ctx, foreign, []domain.Point{p}); err == nil {
		t.Fatal("foreign overwrite")
	}
	if err := v.Delete(ctx, foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	got, err := v.Search(ctx, k, domain.VectorQuery{Text: "Dify", Limit: 4})
	if err != nil || len(got) != 1 || got[0].Content != "Dify workflow" || got[0].Score <= 0 {
		t.Fatal(got, err)
	}
}
