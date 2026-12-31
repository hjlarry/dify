package repo_test

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

type poolCloud struct {
	clusters
	create func([]domain.IdleTiDB) ([]domain.IdleTiDB, error)
}

func (p *poolCloud) CreateBatch(_ context.Context, items []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
	return p.create(items)
}

func TestTiDBReserveAndAllocate(t *testing.T) {
	pool, ctx := pgtest.Open(t), t.Context()
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	store := &repo.Store{Pool: pool, Cache: cache}
	var posted atomic.Int32
	cloud := &poolCloud{create: func(items []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
		posted.Add(1)
		if len(items) != 20 {
			return nil, errors.New("wrong batch size")
		}
		var result []domain.IdleTiDB
		for _, v := range items {
			var stored bool
			err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM tidb_auth_bindings WHERE id=$1 AND cluster_name=$2 AND password=$3 AND cluster_id='' AND NOT active AND tenant_id IS NULL)`, v.ID, v.Name, v.Password).Scan(&stored)
			if err != nil || !stored || len(v.Name) != 32 || len(v.Password) != 16 {
				return nil, errors.New("missing reservation")
			}
			v.ClusterID = "c-" + v.Name
			result = append(result, v)
		}
		return result, nil
	}}
	s := usecase.Service{Store: store, TiDBCloud: cloud}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if err := s.RefillTiDB(ctx, 21); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	count := func(where string, want int) {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM tidb_auth_bindings WHERE "+where).Scan(&n); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
	if posted.Load() != 2 {
		t.Fatal(posted.Load())
	}
	count("cluster_id='c-'||cluster_name AND status='CREATING' AND account='root'", 40)
	tenant := uuid.NewString()
	pgtest.Exec(t, pool, "INSERT INTO tenants(id,name) VALUES($1,'workspace')", tenant)
	if _, err := store.TiDBBinding(ctx, tenant, true); !errors.Is(err, domain.ErrVectorRoute) {
		t.Fatal(err)
	}
	var waiting []domain.IdleTiDB
	s.TiDBStatus = func(_ context.Context, rows []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
		if len(rows) != 20 {
			t.Fatal(len(rows))
		}
		for i, v := range rows {
			if v.Password != "" {
				t.Fatal("status poll requested credentials")
			}
			rows[i].Account = v.ClusterID + ".root"
			if i != 0 {
				rows[i].Endpoint = "https://" + v.ClusterID + ".example"
			}
		}
		waiting = append(waiting, rows[0])
		return rows, nil
	}
	if err := s.RefreshTiDB(ctx); err != nil {
		t.Fatal(err)
	}
	count("status='ACTIVE' AND account=cluster_id||'.root' AND qdrant_endpoint IS NOT NULL", 38)
	count("status='CREATING' AND qdrant_endpoint IS NULL", 2)
	one, err := store.TiDBBinding(ctx, tenant, true)
	if err != nil || one.Account != one.ClusterID+".root" || one.Endpoint != "https://"+one.ClusterID+".example" || len(one.Password) != 16 {
		t.Fatal("wrong reservation", err)
	}
	count("active AND tenant_id IS NOT NULL", 1)
	// A late response cannot overwrite a workspace binding or a replacement cluster.
	pgtest.Exec(t, pool, "UPDATE tidb_auth_bindings SET cluster_id='replacement' WHERE id=$1", waiting[0].ID)
	pgtest.Exec(t, pool, "UPDATE tidb_auth_bindings SET active=true,tenant_id=$2 WHERE id=$1", waiting[1].ID, uuid.NewString())
	for i := range waiting {
		waiting[i].Endpoint = "https://stale.example"
	}
	if err := store.MarkIdleTiDB(ctx, waiting); err != nil {
		t.Fatal(err)
	}
	count("qdrant_endpoint='https://stale.example'", 0)
	var polls int
	s.TiDBStatus = func(_ context.Context, rows []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
		polls++
		if len(rows) != 1 || rows[0].ClusterID != "replacement" {
			t.Fatal(rows)
		}
		rows[0].Account = "ok.root"
		rows[0].Endpoint = "https://new.example"
		return rows, nil
	}
	if err := s.RefreshTiDB(ctx); err != nil || polls != 1 {
		t.Fatal(err, polls)
	}
	count("status='ACTIVE' AND account='ok.root'", 1)
}

func TestTiDBUncertainProvision(t *testing.T) {
	pool, ctx := pgtest.Open(t), t.Context()
	store := &repo.Store{Pool: pool}
	s := usecase.Service{Store: store}
	if !errors.Is(s.RefillTiDB(ctx, 1), domain.ErrVectorRoute) {
		t.Fatal("missing configuration")
	}
	calls := 0
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	lost := errors.New("partial result")
	s.TiDBCloud = &poolCloud{create: func(batch []domain.IdleTiDB) ([]domain.IdleTiDB, error) {
		calls++
		first := batch[0]
		first.ClusterID = "accepted"
		cancel()
		return []domain.IdleTiDB{first}, lost
	}}
	if err := s.RefillTiDB(run, 21); !errors.Is(err, lost) {
		t.Fatal(err)
	}
	if err := s.RefillTiDB(ctx, 20); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	var failed int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM tidb_auth_bindings WHERE status='FAILED' AND cluster_id='' AND NOT active").Scan(&failed); err != nil || failed != 19 {
		t.Fatal(err, failed)
	}
	pending, err := store.PendingIdleTiDB(ctx, "")
	if err != nil || len(pending) != 1 || pending[0].ClusterID != "accepted" {
		t.Fatal(err, pending)
	}
	if _, err := store.ReserveIdleTiDB(ctx, 21); err != nil {
		t.Fatal(err)
	}
	if err := s.RefillTiDB(ctx, 21); err != nil || calls != 1 {
		t.Fatal("retried after producer shutdown", calls, err)
	}
}
