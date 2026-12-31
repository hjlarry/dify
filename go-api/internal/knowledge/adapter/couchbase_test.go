package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/couchbase/gocb/v2"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestCouchbaseScopedIndex(t *testing.T) {
	d := &gocb.SearchIndex{}
	err := json.Unmarshal([]byte(`{"params":{"mapping":{"types":{"docs.Legacy":{"properties":{"embedding":{"fields":[{"name":"embedding","dims":2,"index":true,"type":"vector"}]}}}}}}}`), d)
	if err != nil {
		t.Fatal(err)
	}
	if couchIndexShape(d, "docs.Legacy", 2) != nil || couchIndexShape(d, "docs.Legacy", 3) == nil || couchIndexShape(d, "other.Legacy", 2) == nil {
		t.Fatal(d)
	}
	c := couchTable{dataset: "own"}
	for _, q := range []domain.VectorQuery{{Vector: []float64{1, 0}}, {Text: "workflow knowledge"}} {
		q.Limit = 3
		q.Documents = []string{"allowed", "second"}
		r, e := c.request(q)
		if e != nil {
			t.Fatal(e)
		}
		var raw []byte
		if len(q.Vector) > 0 {
			data := r.VectorSearch.Internal()
			raw, e = json.Marshal(data.Queries[0])
		} else {
			raw, e = json.Marshal(r.SearchQuery)
			if !strings.Contains(string(raw), "text:workflow knowledge") {
				t.Fatal(string(raw))
			}
		}
		if e != nil {
			t.Fatal(e)
		}
		for _, expected := range []string{"metadata.dataset_id", "own", "metadata.document_id", "allowed", "second"} {
			if !strings.Contains(string(raw), expected) {
				t.Fatal(string(raw))
			}
		}
	}
	if _, e := c.request(domain.VectorQuery{Vector: []float64{math.Inf(1)}, Limit: 2}); !errors.Is(e, domain.ErrEmbedding) {
		t.Fatal(e)
	}
}
func TestCouchbaseCancelledBeforeConnect(t *testing.T) {
	v := &Couchbase{ConnectionString: "couchbase://127.0.0.1", Bucket: "lab", Scope: "_default", User: "test", Password: "test"}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := v.Search(ctx, domain.Index{Backend: "couchbase", Collection: "Legacy", Tenant: "test", Dataset: "one"}, domain.VectorQuery{Limit: 1, Text: "test"})
	if !errors.Is(err, context.Canceled) || v.cluster != nil {
		t.Fatal(err)
	}
}
