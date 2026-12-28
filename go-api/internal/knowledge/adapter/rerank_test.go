package adapter_test

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider"
	pd "github.com/langgenius/dify/go-api/internal/provider/domain"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
)

func TestRerankProvider(t *testing.T) {
	app, user := uuid.NewString(), uuid.NewString()
	const secret = "local-rerank-credential"
	var vision atomic.Bool
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if call.Path == "dispatch/model/schema" {
			features := []string{}
			if vision.Load() {
				features = append(features, "vision")
			}
			mock.Send(w, pd.Object{"model_schema": pd.Object{"model": "rank", "model_type": "rerank", "features": features}})
			return
		}
		if call.Path == "dispatch/multimodal_rerank/invoke" {
			data, _ := call.Body["data"].(pd.Object)
			if data["model"] != "rank" || data["model_type"] != "rerank" || data["score_threshold"] != .3 || data["top_n"] != float64(3) ||
				!reflect.DeepEqual(data["docs"], []any{pd.Object{"content_type": "text", "content": "a"}, pd.Object{"content_type": "image", "content": "aW1hZ2U="}, pd.Object{"content_type": "text", "content": "b"}}) {
				t.Error("bad mixed rerank documents")
			}
			if !reflect.DeepEqual(data["query"], pd.Object{"content_type": "text", "content": "rank"}) && !reflect.DeepEqual(data["query"], pd.Object{"content_type": "image", "content": "cXVlcnk="}) {
				t.Error("invalid query")
			}
			mock.Send(w, pd.Object{"model": "rank", "docs": []pd.Object{{"index": 1, "score": .84}}})
			return
		}
		if mock.Models(w, call, pd.Object{"model": "rank", "model_type": "rerank", "fetch_from": "predefined-model", "label": pd.Object{"en_US": "Rank"}}) {
			return
		}
		if call.Path != "dispatch/rerank/invoke" {
			http.NotFound(w, r)
			t.Error(call.Path)
			return
		}
		data, _ := call.Body["data"].(pd.Object)
		key, _ := data["credentials"].(pd.Object)
		if call.Body["app_id"] != app || call.Body["user_id"] != user || call.Identifier != mock.Identifier || data["model"] != "rank" || data["model_type"] != "rerank" || key["api_key"] != secret || !reflect.DeepEqual(data["docs"], []any{"a", "b"}) || data["top_n"] != float64(2) || data["score_threshold"] != .3 {
			t.Error("invalid scoped rerank request")
		}
		docs := []pd.Object{{"index": 1, "score": .82, "text": "b"}, {"index": 0, "score": .4, "text": "a"}}
		switch data["query"] {
		case "duplicate":
			docs[1]["index"] = 1
		case "missing":
			delete(docs[0], "score")
		case "bad-index":
			docs[0]["index"] = 2
		}
		mock.Send(w, pd.Object{"model": "rank", "docs": docs})
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second})
	svc, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	c.JSON("POST", "workspaces/current/model-providers/"+mock.Provider+"/credentials", pd.Object{"credentials": pd.Object{"api_key": secret}}, 201)
	ranker := adapter.Reranker{Resolver: svc, Client: client}
	threshold := .3
	req := domain.RerankRequest{Caller: domain.Caller{App: app, Tenant: c.Tenant, User: user, Role: "end-user"}, TopN: 20, Query: "rank", Threshold: &threshold, Documents: []string{"a", "b"}}
	for _, model := range []*domain.Selection{nil, {Provider: "demo", Model: "rank"}} {
		req.Model = model
		result, err := ranker.Rank(t.Context(), req)
		if err != nil || result.Model.Provider != mock.Provider || len(result.Docs) != 2 || result.Docs[0].Index != 1 || result.Docs[0].Score != .82 {
			t.Fatal(result, err)
		}
	}
	for _, q := range []string{"duplicate", "missing", "bad-index"} {
		req.Query = q
		if _, err := ranker.Rank(t.Context(), req); !errors.Is(err, pd.ErrProtocol) {
			t.Fatal("accepted invalid ranking", q, err)
		}
	}
	req.Query = "rank"
	req.Documents = []string{"a", "upload.png", "b"}
	reads := 0
	req.Images = &domain.RerankImages{Documents: map[int]string{1: "upload"}, Load: func(ctx context.Context, id string) (string, error) {
		reads++
		switch id {
		case "upload":
			return "aW1hZ2U=", nil
		case "input":
			return "cXVlcnk=", nil
		}
		return "", domain.ErrFile
	}}
	got, err := ranker.Rank(t.Context(), req)
	if err != nil || reads != 0 || len(got.Docs) != 2 || got.Docs[0].Index != 2 {
		t.Fatal("text-only fallback", got, reads, err)
	}
	req.Images.KeepWithoutVision = true
	got, err = ranker.Rank(t.Context(), req)
	if err != nil || reads != 0 || !got.Unchanged {
		t.Fatal("unsupported vision model", got, reads, err)
	}
	vision.Store(true)
	for _, id := range []string{"", "input"} {
		req.Images.Query = id
		got, err = ranker.Rank(t.Context(), req)
		if err != nil || len(got.Docs) != 1 || got.Docs[0].Index != 1 || got.Docs[0].Score != .84 {
			t.Fatal(got, err)
		}
	}
	if reads != 3 {
		t.Fatal("unexpected image reads", reads)
	}
	req.Images.Query = "missing"
	if _, err := ranker.Rank(t.Context(), req); !errors.Is(err, domain.ErrFile) {
		t.Fatal(err)
	}
	req.Caller.Tenant = uuid.NewString()
	if _, err := ranker.Rank(t.Context(), req); err == nil {
		t.Fatal("foreign tenant")
	}
	n := 0
	for _, call := range d.Calls() {
		if call.Path == "dispatch/rerank/invoke" {
			n++
			if call.Tenant != c.Tenant {
				t.Fatal("foreign tenant invocation")
			}
		}
	}
	if n != 6 {
		t.Fatal(n)
	}
}
