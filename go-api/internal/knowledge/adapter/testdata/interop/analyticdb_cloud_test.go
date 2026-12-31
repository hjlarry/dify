package interop

import (
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

type localAnalytic struct{ host string }

func (r localAnalytic) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = "http", r.host, r.host
	return http.DefaultTransport.RoundTrip(out)
}

func TestStoredAnalyticCloud(t *testing.T) {
	u, err := url.Parse(os.Getenv("VDB_TEST_HTTP"))
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" {
		t.Fatal("use the loopback AnalyticDB service")
	}
	v := adapter.AnalyticCloud{Region: "cn-hangzhou", Instance: "gp-local", Namespace: "dify", Account: "test", KeyID: "local", KeySecret: "local-only", Password: "test-only", NamespacePassword: "local-ns", Transport: localAnalytic{host: u.Host}}
	k := domain.Index{Backend: "analyticdb", Tenant: "local", Dataset: original, Collection: "LegacyCollection"}
	exerciseStore(t, v, k)
	foreign := k
	foreign.Dataset = other
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Node: node, Document: other, Dataset: other}, Content: "other", Vector: []float64{1, 0}}
	if err := v.Upsert(t.Context(), foreign, []domain.Point{p}); err != nil {
		t.Fatal(err)
	}
	if err := v.Delete(t.Context(), foreign, []string{node}); err != nil {
		t.Fatal(err)
	}
	got, err := v.Search(t.Context(), k, domain.VectorQuery{Vector: p.Vector, Limit: 2})
	if err != nil || len(got) != 1 || got[0].Content != "Dify workflow" {
		t.Fatal(got, err)
	}
}
