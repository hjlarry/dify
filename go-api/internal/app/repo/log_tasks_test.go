package repo_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/repo"
)

func logQueue(t *testing.T) (*repo.Store, domain.Scope) {
	t.Helper()
	server := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { cache.Close() })
	return &repo.Store{Cache: cache, Prefix: "dify"}, domain.Scope{Tenant: uuid.NewString(), Account: uuid.NewString()}
}

func TestLogExportQueue(t *testing.T) {
	s, sc := logQueue(t)
	ctx := t.Context()
	target := uuid.NewString()
	now := time.Now().UTC().Truncate(time.Microsecond)
	f := domain.ExportFilters{Start: &now, Users: []string{uuid.NewString()}}
	var admitted atomic.Int32
	var wait sync.WaitGroup
	for range 10 {
		wait.Go(func() {
			task := domain.NewExportTask(sc, "workflow", target, f, nil, nil, now)
			if err := s.SaveExport(ctx, task, ""); err == nil {
				admitted.Add(1)
			} else if !errors.Is(err, domain.ErrExportBusy) {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	latest, err := s.LatestExport(ctx, sc, "workflow", target)
	if admitted.Load() != 1 || err != nil || latest == nil || latest.Filters.Start == nil || !latest.Filters.Start.Equal(now) || latest.Filters.Users[0] != f.Users[0] {
		t.Fatal(admitted.Load(), latest, err)
	}
	if err = s.SaveExport(ctx, *latest, ""); err != nil {
		t.Fatal("replay", err)
	}
	// The active set is shared across families, the latest pointer is not.
	if err = s.SaveExport(ctx, domain.NewExportTask(sc, "conversation", target, f, nil, nil, now), ""); !errors.Is(err, domain.ErrExportBusy) {
		t.Fatal(err)
	}
	other := domain.Scope{Tenant: sc.Tenant, Account: uuid.NewString()}
	if v, err := s.LatestExport(ctx, other, "workflow", target); err != nil || v != nil {
		t.Fatal(v, err)
	}
	if err = s.SaveExport(ctx, domain.NewExportTask(other, "workflow", target, f, nil, nil, now), ""); err != nil {
		t.Fatal(err)
	}
	if n := s.Cache.LLen(ctx, "dify:log_export_queue:{"+sc.Tenant+"}").Val(); n != 2 {
		t.Fatal(n)
	}
	if page, err := s.ListExportResults(ctx, sc, 0); err != nil || !page.Active || len(page.Results) != 0 {
		t.Fatal(page, err)
	}
	key := "dify:workflow_log_export:{" + sc.Tenant + "}:" + target + ":" + latest.ID
	raw, err := s.Cache.Get(ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	s.Cache.Set(ctx, "dify:workflow_log_export:{"+sc.Tenant+"}:"+target+":"+other.Account, raw, 0)
	if _, err = s.GetExport(ctx, sc, "workflow", target, other.Account); !errors.Is(err, domain.ErrExportMissing) {
		t.Fatal("moved snapshot accepted", err)
	}
	sc.Tenant = uuid.NewString()
	if _, err = s.GetExport(ctx, sc, "workflow", target, latest.ID); !errors.Is(err, domain.ErrExportMissing) {
		t.Fatal(err)
	}
}
