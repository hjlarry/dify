package adapter

import (
	"encoding/json"
	"github.com/alicebob/miniredis/v2"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/redis/go-redis/v9"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestSpaceQdrantSchema(t *testing.T) {
	ctx := t.Context()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer cache.Close()
	var indexes atomic.Int32
	var points atomic.Int32
	const lock = "some:knowledge_fs:vector_init:ws:col"
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			json.NewEncoder(w).Encode(fields{"status": "ok", "result": fields{"points_count": points.Load(), "config": fields{"params": fields{"vectors": fields{"size": 2, "distance": "Cosine"}}}}})
			return
		}
		var v fields
		if r.Method != "PUT" || r.URL.Path != "/collections/col/index" || !server.Exists(lock) || json.NewDecoder(r.Body).Decode(&v) != nil || v["field_name"] != spacePointID || v["field_schema"] != "keyword" {
			t.Error("unexpected DDL", r.Method, r.URL.Path, v)
		}
		indexes.Add(1)
		w.Write([]byte(`{"status":"ok","result":{"status":"completed"}}`))
	}))
	defer host.Close()
	h, _ := newVectorHTTP(domain.VectorEndpoint{URL: host.URL}, "api-key", 0)
	c := qdrantCollection{vectorHTTP: h, base: "/collections/col", tidb: true}
	r := domain.SpaceRequest{Operation: "upsert", Scope: domain.SpaceIndex{Tenant: "ws", Dimension: 2, Kind: "dense"}}
	check := func(want error, n int32) {
		t.Helper()
		_, err := c.prepareSpace(ctx, cache, "some", "col", r)
		if err != want || indexes.Load() != n {
			t.Fatal(err, indexes.Load())
		}
	}
	server.Set(lock, "other")
	check(domain.ErrVectorPending, 0)
	server.Del(lock)
	check(nil, 1)
	if server.Exists(lock) {
		t.Fatal("lease not released")
	}
	points.Store(1)
	check(nil, 1)
	r.Scope.Dimension = 3
	check(domain.ErrVectorStore, 1)
	r.Scope = domain.SpaceIndex{IndexVersion: "database-fts@2"}
	c.tidb = false
	check(domain.ErrVectorStore, 1)
	r.Scope.IndexVersion = "old"
	check(domain.ErrVectorStore, 1)
}
