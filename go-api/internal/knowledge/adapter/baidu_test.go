package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestBaiduMochowQueryScope(t *testing.T) {
	v := Baidu{Database: "test", Account: "local", APIKey: "test-only"}
	k := domain.Index{Collection: "Legacy", Dataset: "owner"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Table, Database, Filter string
			BM25SearchParams        struct{ IndexName, SearchText string }
		}
		if r.URL.RequestURI() != "/v1/row?search" || r.Header.Get("Authorization") != "Bearer account=local&api_key=test-only" || json.NewDecoder(r.Body).Decode(&q) != nil ||
			q.Table != "legacy" || q.Database != "test" || q.BM25SearchParams.IndexName != "content_inverted_idx" || q.Filter != `metadata["dataset_id"] = "owner" AND metadata["document_id"] IN('doc')` {
			t.Error("wrong query", q)
		}
		dataset := "owner"
		if q.BM25SearchParams.SearchText == "foreign" {
			dataset = "other"
		}
		_, _ = fmt.Fprintf(w, `{"code":0,"rows":[{"row":{"id":"node","page_content":"match","metadata":"{\"doc_id\":\"node\",\"dataset_id\":\"%s\",\"document_id\":\"doc\"}"},"score":0.6,"distance":0.03}]}`, dataset)
	}))
	defer srv.Close()
	v.Endpoint = srv.URL
	q := domain.VectorQuery{Text: "match", Limit: 4, Documents: []string{"doc"}, Threshold: .6}
	hits, err := v.Search(t.Context(), k, q)
	if err != nil || len(hits) != 1 || hits[0].Score != .6 || hits[0].Content != "match" {
		t.Fatal(hits, err)
	}
	q.Threshold = .61
	if hits, err = v.Search(t.Context(), k, q); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	q.Text = "foreign"
	if _, err = v.Search(t.Context(), k, q); err == nil {
		t.Fatal("ignored foreign metadata")
	}
	q.Documents = []string{"bad') OR true"}
	if _, err = v.Search(t.Context(), k, q); err == nil {
		t.Fatal("accepted invalid id")
	}
}

func TestBaiduMochowIncompleteInventory(t *testing.T) {
	for _, tail := range []string{`{"code":0,"rows":[],"isTruncated":true,"nextMarker":{"id":"stale"}}`, `{"code":0,"rows":[]}`, `{"code":0,"rows":[],"isTruncated":true}`, `{"code":70,"msg":"private data"}`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.RequestURI() {
			case "/v1/database?list":
				_, _ = fmt.Fprint(w, `{"code":0,"databases":["test"]}`)
			case "/v1/table?list":
				_, _ = fmt.Fprint(w, `{"code":0,"tables":["legacy"]}`)
			case "/v1/row?select":
				var q struct {
					Marker          map[string]string
					ReadConsistency string
				}
				if json.NewDecoder(r.Body).Decode(&q) != nil || q.ReadConsistency != "STRONG" {
					t.Error("expected strong read")
				}
				if q.Marker["id"] != "" {
					_, _ = fmt.Fprint(w, tail)
					return
				}
				_, _ = fmt.Fprint(w, `{"code":0,"rows":[{"id":"stale","metadata":{"doc_id":"stale","dataset_id":"owner","document_id":"doc"}}],"isTruncated":true,"nextMarker":{"id":"stale"}}`)
			default:
				t.Error("unexpected request", r.URL.RequestURI())
			}
		}))
		v := Baidu{Database: "test", Account: "local", APIKey: "test-only", Endpoint: srv.URL}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		err := v.VerifyAndPrune(ctx, domain.Index{Collection: "Legacy", Dataset: "owner"}, nil)
		cancel()
		srv.Close()
		if !errors.Is(err, domain.ErrVectorStore) || strings.Contains(err.Error(), "private data") {
			t.Fatal(err)
		}
	}
}
