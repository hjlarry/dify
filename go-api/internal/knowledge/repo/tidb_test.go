package repo_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/redis/go-redis/v9"
)

type clusters struct {
	calls atomic.Int32
	fail  bool
	ready atomic.Bool
}

func (p *clusters) Create(ctx context.Context, name, password string) (string, error) {
	p.calls.Add(1)
	if p.fail || len(name) != 16 || len(password) != 16 {
		return "", errors.New("ambiguous request")
	}
	return "cluster", nil
}
func (p *clusters) Ready(ctx context.Context, id string) (string, string, error) {
	if !p.ready.Load() || id != "cluster" {
		return "", "", domain.ErrVectorPending
	}
	return "test.root", "https://qdrant-local.example", nil
}
func TestReserveVectorClusterOnce(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.Open(t)
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	defer func() { _ = cache.Close() }()
	p := &clusters{}
	s := repo.Store{Pool: pool, Cache: cache, Clusters: p}
	workspace := func() string {
		id := uuid.NewString()
		pgtest.Exec(t, pool, `INSERT INTO tenants (id,name) VALUES ($1,'cluster')`, id)
		return id
	}
	a, b, c := workspace(), workspace(), workspace()
	pgtest.Exec(t, pool, `INSERT INTO tidb_auth_bindings (id,cluster_id,cluster_name,status,account,password,qdrant_endpoint)
      VALUES ($1,'idle','idle','ACTIVE','test','fixture','https://idle.example')`, uuid.NewString())
	if _, err := s.TiDBEndpoint(ctx, a, false); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	got, err := s.TiDBEndpoint(ctx, a, true)
	if err != nil || got.URL != "https://idle.example" || got.Key != "test:fixture" || p.calls.Load() != 0 {
		t.Fatal("idle binding not used", err)
	}
	bound, err := s.TiDBBinding(ctx, a, false)
	if err != nil || bound.ClusterID != "idle" || bound.Account != "test" || bound.Password != "fixture" || bound.Endpoint != got.URL {
		t.Fatal("unexpected cluster", err)
	}
	if data, err := json.Marshal(bound); err != nil || string(data) != "{}" {
		t.Fatal("binding is serializable")
	}
	pgtest.Exec(t, pool, `UPDATE tidb_auth_bindings SET qdrant_endpoint=NULL WHERE tenant_id=$1`, a)
	if _, err = s.TiDBBinding(ctx, a, false); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	s.TiDBFallback = "https://gateway.example"
	if bound, err = s.TiDBBinding(ctx, a, false); err != nil || bound.Endpoint != s.TiDBFallback {
		t.Fatal("missing fallback", err)
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := s.TiDBEndpoint(ctx, b, true); !errors.Is(err, domain.ErrVectorPending) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	var n int
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM tidb_auth_bindings WHERE tenant_id=$1 AND status='CREATING' AND cluster_id='cluster'`, b).Scan(&n); err != nil || n != 1 || p.calls.Load() != 1 {
		t.Fatal(n, err, p.calls.Load())
	}
	p.ready.Store(true)
	if got, err = s.TiDBEndpoint(ctx, b, false); err != nil || got.URL != "https://qdrant-local.example" || !strings.HasPrefix(got.Key, "test.root:") {
		t.Fatal("not ready", err)
	}
	pgtest.Exec(t, pool, "UPDATE tidb_auth_bindings SET active=false WHERE tenant_id=$1", b)
	if _, err = s.TiDBEndpoint(ctx, b, true); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	p.fail = true
	for range 3 {
		if _, err = s.TiDBEndpoint(ctx, c, true); !errors.Is(err, domain.ErrVectorRoute) {
			t.Fatal(err)
		}
	}
	if err = pool.QueryRow(ctx, `SELECT count(*) FROM tidb_auth_bindings WHERE tenant_id=$1 AND status='FAILED'`, c).Scan(&n); err != nil || n != 1 || p.calls.Load() != 2 {
		t.Fatal(n, err, p.calls.Load())
	}
}

func TestSpaceBindingNonce(t *testing.T) {
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	defer func() { _ = cache.Close() }()
	store := repo.Store{Cache: cache, Prefix: "secret"}
	var won atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			err := store.ClaimSpaceNonce(t.Context(), "123")
			if err == nil {
				won.Add(1)
			} else if err != domain.ErrSpaceSignature {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if won.Load() != 1 || server.TTL("secret:knowledge_fs:tidb_nonce:v1:123") != 121*time.Second {
		t.Fatal(won.Load(), server.Keys())
	}
	server.FastForward(121 * time.Second)
	if err := store.ClaimSpaceNonce(t.Context(), "123"); err != nil {
		t.Fatal(err)
	}
	if err := cache.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.ClaimSpaceNonce(t.Context(), "other"); err != domain.ErrBindingAuthUnavailable {
		t.Fatal(err)
	}
}
