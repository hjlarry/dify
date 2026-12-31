package adapter

import (
	"encoding/json"
	"fmt"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestExternalKnowledgeProtocol(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/retrieval" || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Error("invalid request")
		}
		var body domain.Object
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		opts := domain.Child(body["retrieval_setting"])
		switch body["query"] {
		case "":
			if body["knowledge_id"] != "" || len(body) != 3 || opts["top_k"] != 1.0 || opts["score_threshold"] != 0.0 {
				t.Error(body)
			}
			w.WriteHeader(400)
		case "valid":
			if body["knowledge_id"] != "db" || len(body) != 4 || opts["top_k"] != 2.0 || opts["score_threshold"] != 0.7 || domain.Child(body["metadata_condition"])["logic"] != "or" {
				t.Error(body)
			}
			_, _ = fmt.Fprint(w, `{"records":[{"content":"答案","score":0.8,"metadata":{"tags":["q"]}},{"content":"","title":"hello"}]}`)
		case "failed":
			w.WriteHeader(403)
		default:
			if opts["score_threshold"] != 0.0 {
				t.Error(body)
			}
			_, _ = fmt.Fprint(w, body["query"])
		}
	}))
	defer srv.Close()
	client := &ExternalClient{client: srv.Client()}
	ctx := t.Context()
	s := domain.ExternalSettings{Endpoint: srv.URL + "/v1///", Key: "secret"}
	if err := NewExternalClient().Check(ctx, s); err == nil || calls.Load() != 0 {
		t.Fatal("private network request allowed")
	}
	if err := client.Check(ctx, s); err != nil {
		t.Fatal(err)
	}
	q := domain.ExternalRequest{Settings: s, KnowledgeID: "db", Query: "valid", Retrieval: domain.Object{"top_k": 2, "score_threshold_enabled": true, "score_threshold": .7}, Filters: domain.Object{"logic": "or"}}
	got, err := client.Retrieve(ctx, q)
	if err != nil || len(got) != 2 || got[0].Content != "答案" || got[0].Title != nil || got[1].Score != nil {
		t.Fatal(got, err)
	}
	q.Retrieval["score_threshold_enabled"] = false
	for _, input := range []string{"failed", "invalid", `{}`, `{"records":null}`, `{"records":[null]}`, `{"records":[{"content":null}]}`, `{"records":[{"content":"x","score":true}]}`, `{"records":[{"content":"x","metadata":[]}]}`} {
		q.Query = input
		if _, err = client.Retrieve(ctx, q); err != domain.ErrRetrieval {
			t.Fatal(input, err)
		}
	}
}
