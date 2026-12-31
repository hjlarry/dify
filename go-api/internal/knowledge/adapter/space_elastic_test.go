package adapter

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceElasticCloud(t *testing.T) {
	var calls atomic.Int32
	var mismatch atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "ApiKey private" || r.URL.Path != "/root/_bulk" || r.Header.Get("Content-Type") != "application/x-ndjson" || r.URL.Query().Get("refresh") != "wait_for" {
			t.Error("bulk request")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || bytes.Count(raw, []byte("\n")) != 4 || !bytes.Contains(raw, []byte("one")) || !bytes.Contains(raw, []byte("two")) {
			t.Error("lost payload on retry")
		}
		if calls.Add(1) <= 2 {
			http.Error(w, "private", http.StatusServiceUnavailable)
			return
		}
		if mismatch.Load() {
			_, _ = w.Write([]byte(`{"items":[{"index":{"_id":"one","status":201}},{"index":{"_id":"two","status":400,"error":"private"}}]}`))
		} else {
			_, _ = w.Write([]byte(`{"items":[{"index":{"_id":"one","status":200}},{"index":{"_id":"two","status":201}}]}`))
		}
	}))
	defer server.Close()
	path := filepath.Join(t.TempDir(), "root.crt")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Elasticsearch{Cloud: true, CloudURL: server.URL + "/root/", APIKey: "private", CA: path, Retries: 50, TimeoutMS: 100000}
	c, err := cfg.client()
	if err != nil || c.client.Timeout != 60*time.Second || c.retries != 2 {
		t.Fatal(err)
	}
	r := domain.SpaceRequest{Operation: "upsert", Points: []domain.SpacePoint{{ID: "one"}, {ID: "two"}}}
	if err = c.bulk(t.Context(), "scope", r); err != nil || calls.Load() != 3 {
		t.Fatal(err, calls.Load())
	}
	mismatch.Store(true)
	if err = c.bulk(t.Context(), "scope", r); err != domain.ErrVectorStore || calls.Load() != 4 {
		t.Fatal("partial bulk response accepted")
	}
	cfg.CA += "-missing"
	if _, err = cfg.client(); err == nil {
		t.Fatal("missing CA")
	}
}

func TestSpaceElasticQuery(t *testing.T) {
	var i atomic.Int32
	responses := []string{
		`{"hits":{"hits":[{"_id":"one","_score":0.125}]}}`,
		`{"hits":{"hits":[]},"timed_out":true}`,
		`{"hits":{"hits":[]},"_shards":{"failed":1}}`,
		`{"hits":{"hits":[{"_id":"one","_score":null}]}}`,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "user" || p != "password" {
			t.Error("missing authentication")
		}
		if strings.HasSuffix(r.URL.Path, "/_mget") {
			_, _ = w.Write([]byte(`{"docs":[{"_id":"one","found":false}]}`))
			return
		}
		var query fields
		if json.NewDecoder(r.Body).Decode(&query) != nil || r.URL.Query().Get("allow_partial_search_results") != "false" {
			t.Error("partial search")
		}
		knn := query["knn"].(fields)
		if knn["num_candidates"] != 128.0 || knn["filter"].(fields)["ids"].(fields)["values"].([]any)[0] != "one" {
			t.Error("unexpected nearest-neighbor filter")
		}
		_, _ = w.Write([]byte(responses[i.Add(1)-1]))
	}))
	defer server.Close()
	c, err := (Elasticsearch{Host: strings.TrimPrefix(server.URL, "http://"), Port: 9200, User: "user", Password: "password"}).client()
	if err != nil || c.endpoint != server.URL {
		t.Fatal(err)
	}
	req := domain.SpaceRequest{IDs: []string{"one"}, Scope: domain.SpaceIndex{Kind: "dense", Dimension: 3}, Operation: "search", Limit: 32}
	for j := range responses {
		hits, err := c.search(t.Context(), "index", req)
		if j == 0 {
			if err != nil || len(hits) != 1 || *hits[0].Score != -.75 {
				t.Fatal(hits, err)
			}
		} else if err == nil {
			t.Fatal("incomplete search", j)
		}
	}
	if _, err = c.get(t.Context(), "index", []string{"one", "two"}); err == nil {
		t.Fatal("partial read")
	}
	for _, scope := range []domain.SpaceIndex{{IndexVersion: "database-fts@2"}, {IndexVersion: "legacy"}, {Dimension: 256}} {
		var config elasticMapping
		data, _ := json.Marshal(fields{"mappings": esSpaceMapping(scope)})
		if json.Unmarshal(data, &config) != nil || !config.valid(scope) {
			t.Fatal(string(data))
		}
		config.Mappings.Source.Enabled = new(bool)
		if !scope.Text() && config.valid(scope) {
			t.Fatal("source disabled")
		}
	}
}

func TestSpaceElasticInvalidRoutes(t *testing.T) {
	for _, cfg := range []Elasticsearch{
		{Cloud: true, CloudURL: "https://search.test"},
		{Host: "search.test", User: "local"},
		{Host: "https://other@search.test", User: "local", Password: "test"},
		{Host: "search.test", Port: 65536, User: "local", Password: "test"},
		{Host: "ftp://search.test", Port: 9200, User: "local", Password: "test"},
		{Cloud: true, CloudURL: "https://search.test", APIKey: "test", CA: filepath.Join(t.TempDir(), "missing.crt")},
	} {
		if _, err := cfg.client(); err == nil {
			t.Fatal("accepted invalid search route", cfg.Host)
		}
	}
}
