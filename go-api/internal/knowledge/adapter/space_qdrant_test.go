package adapter

import (
	"context"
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
	defer func() { _ = cache.Close() }()
	var indexes atomic.Int32
	var points atomic.Int32
	const lock = "some:knowledge_fs:vector_init:ws:col"
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			_ = json.NewEncoder(w).Encode(fields{"status": "ok", "result": fields{"points_count": points.Load(), "config": fields{"params": fields{"vectors": fields{"size": 2, "distance": "Cosine"}}}}})
			return
		}
		var v fields
		if r.Method != "PUT" || r.URL.Path != "/collections/col/index" || !server.Exists(lock) || json.NewDecoder(r.Body).Decode(&v) != nil || v["field_name"] != spacePointID || v["field_schema"] != "keyword" {
			t.Error("unexpected DDL", r.Method, r.URL.Path, v)
		}
		indexes.Add(1)
		_, _ = w.Write([]byte(`{"status":"ok","result":{"status":"completed"}}`))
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
	if err := server.Set(lock, "other"); err != nil {
		t.Error(err)
	}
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
			_ = json.NewEncoder(w).Encode(fields{"status": "ok", "result": rows})
		case "/collections/old/points/delete":
			if len(body.Points) != 1 || r.URL.Query().Get("wait") != "true" {
				t.Error("legacy delete selector")
			}
			deletes.Add(1)
			_, _ = w.Write([]byte(`{"status":"ok","result":{"status":"completed"}}`))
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

func TestSpaceQdrantIndexedGateway(t *testing.T) {
	var search, deletes, checks atomic.Int32
	var pending atomic.Bool
	var wrongSchema atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("api-key") != "tenant-key" {
			t.Error("wrong binding")
		}
		if r.Method == "GET" {
			kind := "keyword"
			if wrongSchema.Load() {
				kind = "text"
			}
			_ = json.NewEncoder(w).Encode(fields{"status": "ok", "result": fields{
				"payload_schema": fields{spacePointID: fields{"data_type": kind}},
				"config":         fields{"params": fields{"vectors": fields{"size": 2, "distance": "Cosine"}}},
			}})
			return
		}
		var request struct {
			Filter struct {
				Must []struct {
					Key   string
					Match struct{ Any []string }
				}
			}
			WithPayload bool `json:"with_payload"`
			IDs         []string
		}
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("invalid gateway request")
		}
		if r.URL.Path == "/collections/col/points" {
			checks.Add(1)
			if !slices.Equal(request.IDs, []string{"p", "q"}) || request.WithPayload {
				t.Error("unscoped deletion check")
			}
			if pending.Load() {
				_, _ = w.Write([]byte(`{"status":"ok","result":[{"id":"q"}]}`))
			} else {
				_, _ = w.Write([]byte(`{"status":"ok","result":[]}`))
			}
			return
		}
		must := request.Filter.Must
		if len(must) != 1 || must[0].Key != spacePointID || !slices.Equal(must[0].Match.Any, []string{"p", "q"}) {
			t.Error("incorrect selector", must)
		}
		switch r.URL.Path {
		case "/collections/col/points/search":
			search.Add(1)
			if !request.WithPayload {
				t.Error("TiDB requires payload in filtered queries")
			}
			_, _ = w.Write([]byte(`{"status":"ok","result":[{"id":"q","score":0.8}]}`))
		case "/collections/col/points/delete":
			deletes.Add(1)
			if r.URL.Query().Get("wait") != "true" {
				t.Error("missing acknowledgement")
			}
			_, _ = w.Write([]byte(`{"status":"ok","result":{"status":"completed"}}`))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer server.Close()
	q := Qdrant{Endpoint: domain.VectorEndpoint{URL: "http://127.0.0.1:1", Key: "other"},
		TenantBinding: func(_ context.Context, tenant string, write bool) (domain.VectorEndpoint, error) {
			if tenant != "owned" {
				return domain.VectorEndpoint{}, domain.ErrVectorPending
			}
			if write {
				t.Error("unexpected allocation")
			}
			return domain.VectorEndpoint{URL: server.URL, Key: "tenant-key"}, nil
		}}
	ctx := t.Context()
	for _, tc := range []struct {
		scope domain.SpaceIndex
		want  error
	}{
		{domain.SpaceIndex{IndexVersion: "database-fts@2"}, domain.ErrVectorRoute},
		{domain.SpaceIndex{Tenant: "other"}, domain.ErrVectorPending},
	} {
		if _, err := q.SpaceClient(ctx, tc.scope, false, nil, ""); err != tc.want {
			t.Fatal(err)
		}
	}
	r := domain.SpaceRequest{Operation: "search", Scope: domain.SpaceIndex{Tenant: "owned", Dimension: 2, Kind: "dense"}, IDs: []string{"p", "q"}, Vector: []float64{1, 0}, Limit: 1}
	client, err := q.SpaceClient(ctx, r.Scope, false, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	wrongSchema.Store(true)
	if _, err := client.Execute(ctx, "col", r); err != domain.ErrVectorStore {
		t.Fatal(err)
	}
	wrongSchema.Store(false)
	hits, err := client.Execute(ctx, "col", r)
	if err != nil || len(hits.Matches) != 1 || hits.Matches[0].ID != "q" || search.Load() != 1 {
		t.Fatal(hits, err)
	}
	r.Operation, r.Vector = "delete", nil
	pending.Store(true)
	if _, err := client.Execute(ctx, "col", r); err != domain.ErrVectorStore {
		t.Fatal("partial delete", err)
	}
	pending.Store(false)
	if _, err := client.Execute(ctx, "col", r); err != nil || deletes.Load() != 2 || checks.Load() != 2 {
		t.Fatal(err, deletes.Load(), checks.Load())
	}
}

func TestSpaceQdrantIndexRace(t *testing.T) {
	var field atomic.Value
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		_ = json.NewEncoder(w).Encode(fields{"status": "ok", "result": fields{
			"config":         fields{"params": fields{"vectors": fields{}}},
			"payload_schema": fields{"terms": fields{"data_type": field.Load()}},
		}})
	}))
	defer server.Close()
	h, err := newVectorHTTP(domain.VectorEndpoint{URL: server.URL}, "api-key", 0)
	if err != nil {
		t.Fatal(err)
	}
	c := qdrantCollection{vectorHTTP: h, base: "/collections/index"}
	field.Store("integer")
	if err := c.addKeyword(t.Context(), "terms"); err == nil {
		t.Fatal("accepted wrong index after conflict")
	}
	field.Store("keyword")
	if err := c.addKeyword(t.Context(), "terms"); err != nil {
		t.Fatal(err)
	}
}
