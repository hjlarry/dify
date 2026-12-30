package adapter

import (
	"encoding/json"
	"fmt"
	"github.com/alicebob/miniredis/v2"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/redis/go-redis/v9"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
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

func TestSpaceQdrantLexical(t *testing.T) {
	v, terms := spaceLexical("hello 测试 测试 April")
	if !slices.Equal(terms, []string{"April", "hello", "测试"}) || !slices.Equal(v["indices"].([]uint32), []uint32{754077114, 1258188449, 1789457564}) {
		t.Fatal(v)
	}
	for i, want := range []float64{0.4532946552278861, 0.4532946552278861, 0.7674945674619879} {
		if math.Abs(v["values"].([]float64)[i]-want) > 1e-14 {
			t.Fatal(v)
		}
	}
}

func TestSpaceQdrantLegacyGateway(t *testing.T) {
	var calls, deletes atomic.Int32
	var foreign, undeleted atomic.Bool
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs, Points []string
			WithVector  bool `json:"with_vector"`
			WithPayload bool `json:"with_payload"`
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Error("unexpected request")
		}
		switch r.URL.Path {
		case "/collections/old/points":
			rows := []fields{}
			if body.WithVector {
				calls.Add(1)
				if len(body.IDs) > 64 || body.WithPayload {
					t.Error("unbounded read")
				}
				for _, id := range body.IDs {
					v := []int{0, 1}
					if id == "127" {
						v = []int{4, 0}
					}
					if foreign.Load() {
						id = "external"
					}
					rows = append(rows, fields{"id": id, "vector": v})
				}
			} else if undeleted.Load() {
				rows = append(rows, fields{"id": "127"})
			}
			json.NewEncoder(w).Encode(fields{"status": "ok", "result": rows})
		case "/collections/old/points/delete":
			if len(body.Points) != 1 || r.URL.Query().Get("wait") != "true" {
				t.Error("legacy delete selector")
			}
			deletes.Add(1)
			w.Write([]byte(`{"status":"ok","result":{"status":"completed"}}`))
		default:
			t.Error("unfiltered search", r.URL.Path)
		}
	}))
	defer host.Close()
	h, _ := newVectorHTTP(domain.VectorEndpoint{URL: host.URL}, "api-key", 0)
	c := qdrantCollection{vectorHTTP: h, base: "/collections/old", tidb: true}
	r := domain.SpaceRequest{Scope: domain.SpaceIndex{Dimension: 2}, Vector: []float64{1, 0}, Limit: 2}
	for i := range 129 {
		r.IDs = append(r.IDs, fmt.Sprint(i))
	}
	ctx := t.Context()
	hits, err := c.searchSpaceLegacy(ctx, r)
	if err != nil || len(hits) != 2 || hits[0].ID != "127" || *hits[0].Score != 1 || hits[1].ID != "0" || calls.Load() != 3 {
		t.Fatal(hits, err)
	}
	foreign.Store(true)
	if _, err = c.searchSpaceLegacy(ctx, r); err == nil {
		t.Fatal("unauthorized point accepted")
	}
	info := new(spaceQdrantSchema)
	if json.Unmarshal([]byte(`{"payload_schema":{"content_hash":{"data_type":"keyword"}}}`), info) != nil {
		t.Fatal("schema")
	}
	r.IDs = r.IDs[125:]
	undeleted.Store(true)
	if err = c.eraseSpace(ctx, r, info); err == nil || deletes.Load() != 4 {
		t.Fatal("accepted incomplete deletion")
	}
	undeleted.Store(false)
	if err = c.eraseSpace(ctx, r, info); err != nil || deletes.Load() != 8 {
		t.Fatal(err)
	}
}
