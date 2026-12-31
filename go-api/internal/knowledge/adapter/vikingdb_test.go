package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestVikingDBCompleteIndex(t *testing.T) {
	ids := make([]string, 5001)
	for n := range ids {
		ids[n] = fmt.Sprintf("p%05d", n)
	}
	row := func(id string) vikingRow {
		return vikingRow{ID: id, Group: "owner", Metadata: fmt.Sprintf(`{"doc_id":"%s","document_id":"d","dataset_id":"owner"}`, id)}
	}
	var behind, removed atomic.Bool
	behind.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Authorization"), "/region/air/request") {
			t.Error("unexpected signature scope")
		}
		if r.URL.Path == "/api/collection/info" {
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"primary_key":"id","fields":[{"field_name":"vector","field_type":"vector","dim":2}]}}`)
			return
		}
		var q struct {
			Keys   []string `json:"primary_keys"`
			Search struct {
				Limit    int
				Excluded []string `json:"primary_key_not_in"`
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/api/collection/fetch_data":
			if r.Method != "GET" || len(q.Keys) > 100 {
				t.Error("invalid fetch")
			}
			rows := make([]vikingRow, 0, len(q.Keys))
			for _, id := range q.Keys {
				rows = append(rows, row(id))
			}
			_ = json.NewEncoder(w).Encode(fields{"code": 0, "data": rows})
		case "/api/index/search":
			start := len(q.Search.Excluded)
			hits := []vikingHit{}
			end := len(ids)
			if behind.Load() {
				end--
			}
			for i := start; i < min(q.Search.Limit+start, end); i++ {
				hits = append(hits, vikingHit{ID: ids[i], Fields: row(ids[i])})
			}
			_ = json.NewEncoder(w).Encode(fields{"code": 0, "data": [][]vikingHit{hits}})
		case "/api/collection/del_data":
			if !slices.Equal(q.Keys, ids[5000:]) || behind.Load() {
				t.Error("premature or incorrect deletion")
			}
			removed.Store(true)
			_, _ = fmt.Fprint(w, `{"code":0}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer srv.Close()
	v := VikingDB{Host: strings.TrimPrefix(srv.URL, "http://"), Scheme: "http", Region: "region", AccessKey: "test", Secret: "test-only", SocketTimeout: 5 * time.Second}
	k := domain.Index{Collection: "Legacy", Dataset: "owner"}
	// A visible stale row must survive if a replacement is still absent
	// from the index even though the primary store can already see it.
	if err := v.VerifyAndPrune(t.Context(), k, ids[1:]); err == nil || removed.Load() {
		t.Fatal("incomplete index accepted")
	}
	behind.Store(false)
	if err := v.VerifyAndPrune(t.Context(), k, ids[:5000]); err != nil || !removed.Load() {
		t.Fatal("lost the last page", err)
	}
}

func TestVikingDBRejectsPartialFetch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"code":0,"data":[{"id":"first","message":"no data found"}]}`)
	}))
	defer srv.Close()
	v := VikingDB{Host: strings.TrimPrefix(srv.URL, "http://"), Scheme: "http", Region: "region", AccessKey: "test", Secret: "test-only", SocketTimeout: time.Second}
	c, err := v.open(domain.Index{Collection: "Legacy", Dataset: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.client.CloseIdleConnections()
	if _, err = c.owned(t.Context(), []string{"first", "missing"}); err == nil {
		t.Fatal("missing reply accepted as free key")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = c.owned(ctx, []string{"first"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
