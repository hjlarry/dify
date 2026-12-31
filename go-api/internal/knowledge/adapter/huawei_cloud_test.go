package adapter

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestHuaweiCloudFilterAndHosts(t *testing.T) {
	var calls atomic.Int32
	first := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer first.Close()
	peer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if !ok || user != "account" || pw != "private" || r.URL.Path != "/root/old/_search" {
			t.Error(r.URL)
		}
		data, _ := io.ReadAll(r.Body)
		var q fields
		if json.Unmarshal(data, &q) != nil {
			t.Error(string(data))
		}
		vec := domain.Child(domain.Child(domain.Child(q["query"])["vector"])["vector"])
		if vec["topk"] != float64(2) || vec["filter"] == nil || vec["vector"] == nil || q["knn"] != nil {
			t.Error(string(data))
		}
		for _, field := range []string{"metadata.dataset_id.keyword", "metadata.document_id.keyword", "metadata.document_id", "metadata.dataset_id"} {
			if !strings.Contains(string(data), `"`+field+`"`) {
				t.Error(field)
			}
		}
		_, _ = io.WriteString(w, `{"_shards":{"failed":0},"hits":{"hits":[
 {"_id":"a","_score":0.9,"_source":{"page_content":"hit","metadata":{"doc_id":"a","dataset_id":"ds","document_id":"doc"}}},
 {"_id":"b","_score":0.99,"_source":{"metadata":{"doc_id":"b","dataset_id":"foreign","document_id":"doc"}}}]}}`)
	}))
	defer peer.Close()
	ca := filepath.Join(t.TempDir(), "issuer.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: peer.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	v := Elasticsearch{HuaweiHosts: first.URL + "/root, " + peer.URL + "/root", User: "account", Password: "private", CA: ca}
	k := domain.Index{Backend: "huawei_cloud", Tenant: "test", Dataset: "ds", Collection: "Old"}
	q := domain.VectorQuery{Vector: []float64{1, 0}, Documents: []string{"doc"}, Limit: 2}
	got, err := v.Search(t.Context(), k, q)
	if err != nil || len(got) != 1 || got[0].Score != .9 || calls.Load() != 1 {
		t.Fatal(got, err, calls.Load())
	}
	v.HuaweiHosts = first.URL + ",http://127.0.0.1:9200"
	if _, err = v.Search(t.Context(), k, q); !errors.Is(err, domain.ErrVectorRoute) || calls.Load() != 1 {
		t.Fatal(err)
	}
}
