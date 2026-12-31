package adapter

import (
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestMilvusReplacementRequiresAcknowledgement(t *testing.T) {
	const pk = int64(471520343113334941)
	p := domain.Point{VectorMetadata: domain.VectorMetadata{Dataset: "owner", Document: "doc", Node: "n"}, Content: "hello", Vector: []float64{.1, .5}}
	k := domain.Index{Dataset: "owner", Collection: "Original", Backend: "milvus"}
	var mode atomic.Int32
	var inserted, deleted atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body fields
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer local" || json.NewDecoder(r.Body).Decode(&body) != nil || body["collectionName"] != k.Collection || body["dbName"] != "custom" {
			t.Error("scope or authentication")
			return
		}
		var reply any
		switch r.URL.Path {
		case "/v2/vectordb/collections/describe":
			reply = fields{"autoId": true, "collectionName": k.Collection}
		case "/v2/vectordb/entities/query":
			if body["consistencyLevel"] != "Strong" || body["filter"] != `metadata["dataset_id"] == "owner" and metadata["doc_id"] in ["n"]` {
				t.Error(body)
			}
			metadata := p.VectorMetadata
			if mode.Load() == 0 {
				metadata.Dataset = "other"
			}
			reply = []fields{{"id": pk, "metadata": metadata}}
		case "/v2/vectordb/entities/insert":
			inserted.Add(1)
			if mode.Load() == 1 {
				_, _ = fmt.Fprint(w, `{"code":1100,"message":"private failure"}`)
				return
			}
			reply = fields{"insertCount": mode.Load() - 2}
		case "/v2/vectordb/entities/delete":
			deleted.Add(1)
			if mode.Load() != 3 || body["filter"] != `metadata["dataset_id"] == "owner" and id in [471520343113334941]` {
				t.Error(body)
			}
			reply = fields{"deleteCount": 1}
		default:
			t.Error(r.URL)
		}
		_ = json.NewEncoder(w).Encode(fields{"code": 0, "data": reply})
	}))
	defer srv.Close()
	v := Milvus{URI: srv.URL, Database: "custom", Token: "local", User: "unused", Password: "unused"}
	for i := range int32(4) {
		mode.Store(i)
		err := v.Upsert(t.Context(), k, []domain.Point{p})
		if i < 3 && !errors.Is(err, domain.ErrVectorStore) || i == 3 && err != nil {
			t.Fatal(i, err)
		}
	}
	if inserted.Load() != 3 || deleted.Load() != 1 {
		t.Fatal(inserted.Load(), deleted.Load())
	}
	if err := v.Upsert(t.Context(), k, []domain.Point{p, p}); !errors.Is(err, domain.ErrEmbedding) {
		t.Fatal(err)
	}
}

func TestMilvusTLSAndScopedHits(t *testing.T) {
	k := domain.Index{Backend: "milvus", Collection: "Test", Dataset: "own"}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req fields
		if r.Header.Get("Authorization") != "Bearer service:pw" || json.NewDecoder(r.Body).Decode(&req) != nil || req["dbName"] != "default" || req["annsField"] != "vector" || req["filter"] != `metadata["dataset_id"] == "own" and metadata["document_id"] in ["doc"]` {
			t.Error(req)
		}
		var hits []fields
		for _, id := range []string{"match", "foreign", "outside", "boundary"} {
			meta := domain.VectorMetadata{Dataset: "own", Document: "doc", Node: id}
			distance := .7
			switch id {
			case "foreign":
				meta.Dataset = "foreign"
			case "outside":
				meta.Document = "other"
			case "boundary":
				distance = .6
			}
			encoded, _ := json.Marshal(meta)
			hits = append(hits, fields{"page_content": id, "distance": distance, "metadata": string(encoded)})
		}
		_ = json.NewEncoder(w).Encode(fields{"code": 0, "data": hits})
	}))
	defer server.Close()
	cert := filepath.Join(t.TempDir(), "server.pem")
	if err := os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	v := Milvus{URI: strings.Replace(server.URL, "https:", "http:", 1), Secure: true, ServerPEM: cert, ServerName: "example.com", User: "service", Password: "pw"}
	query := domain.VectorQuery{Vector: []float64{1, 0}, Limit: 4, Documents: []string{"doc"}, Threshold: .6}
	hits, err := v.Search(t.Context(), k, query)
	if err != nil || len(hits) != 1 || hits[0].Node != "match" || hits[0].Score != .7 {
		t.Fatal(hits, err)
	}
	v.ServerPEM = cert + ".missing"
	if _, err = v.Search(t.Context(), k, query); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	v.ServerPEM = cert
	v.ServerName = "unexpected.invalid"
	if _, err = v.Search(t.Context(), k, query); !errors.Is(err, domain.ErrVectorStore) {
		t.Fatal(err)
	}
}
