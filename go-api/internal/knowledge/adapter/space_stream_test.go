package adapter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
)

func TestSpaceStreamRequestBoundary(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected stream request") }))
	defer server.Close()
	c := &SpaceClient{endpoint: server.URL, client: server.Client()}
	valid := domain.ProductStream{Trace: "trace", Token: "test", Space: "wiki", Payload: domain.Object{"knowledgeSpaceId": "wiki"}}
	op, ok := domain.ProductSpec("createQuery")
	if !ok || op.MaxRequest <= 0 || op.MaxRequest > 16<<20 {
		t.Fatal(op)
	}
	check := func(v domain.ProductStream, want error) {
		t.Helper()
		if _, err := c.ProductStream(t.Context(), v); !errors.Is(err, want) {
			t.Fatal(err, want)
		}
	}
	for _, mutate := range []func(*domain.ProductStream){
		func(s *domain.ProductStream) { s.Space = "other" },
		func(s *domain.ProductStream) { s.Task = "task" },
		func(s *domain.ProductStream) { s.Task = "../task"; s.Payload = nil },
		func(s *domain.ProductStream) { s.Query = map[string]string{"extra": "yes"} },
		func(s *domain.ProductStream) { s.Query = map[string]string{"knowledgeSpaceId": "other"} },
		func(s *domain.ProductStream) {
			s.Payload = domain.Object{"knowledgeSpaceId": "wiki", "query": make(chan bool)}
		},
	} {
		v := valid
		mutate(&v)
		check(v, domain.ErrProductRequest)
	}
	check(domain.ProductStream{}, domain.ErrProductOperation)
	oversized := valid
	oversized.Payload = domain.Object{"knowledgeSpaceId": "wiki", "query": strings.Repeat("x", int(op.MaxRequest))}
	check(oversized, domain.SpaceRejection(413))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.ProductStream(ctx, valid); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.endpoint = "://invalid"
	check(valid, domain.ErrRetrieval)
}
