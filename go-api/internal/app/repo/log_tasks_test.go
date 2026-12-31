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
	t.Cleanup(func() { _ = cache.Close() })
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

func TestLogExportClaims(t *testing.T) {
	s, sc := logQueue(t)
	ctx := t.Context()
	save := func() domain.ExportTask {
		t.Helper()
		v := domain.NewExportTask(sc, "agent", uuid.NewString(), domain.ExportFilters{}, nil, nil, time.Now())
		if err := s.SaveExport(ctx, v, ""); err != nil {
			t.Fatal(err)
		}
		return v
	}
	key := func(v domain.ExportTask) string {
		return "dify:agent_log_export:{" + v.Tenant + "}:" + v.Target + ":" + v.ID
	}
	read := func(v domain.ExportTask) domain.ExportTask {
		t.Helper()
		got, err := s.GetExport(ctx, sc, v.Kind, v.Target, v.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	first, second, third := save(), save(), save()
	tenants, _, err := s.ExportTenants(ctx, 0)
	if err != nil || len(tenants) != 1 || tenants[0] != sc.Tenant {
		t.Fatal(tenants, err)
	}
	ch := make(chan domain.ExportTask, 12)
	var group sync.WaitGroup
	for range cap(ch) {
		group.Go(func() {
			v, err := s.ClaimExport(ctx, sc.Tenant)
			if err != nil {
				t.Error(err)
			}
			if v.ID != "" {
				ch <- v
			}
		})
	}
	group.Wait()
	if len(ch) != 1 {
		t.Fatal("concurrent owners", len(ch))
	}
	claimed := <-ch
	if claimed.ID != first.ID || claimed.Token == "" || claimed.Attempt != 1 || read(first).Token != "" {
		t.Fatal("invalid owner")
	}
	if _, err = s.CancelExport(ctx, first, sc.Account); !errors.Is(err, domain.ErrExportCancel) {
		t.Fatal("canceled running task", err)
	}
	for range 2 {
		if got, err := s.CancelExport(ctx, second, sc.Account); err != nil || got.Status != "canceled" {
			t.Fatal(got, err)
		}
	}
	for _, p := range []domain.ExportProgress{{Stage: "writing", Rows: 12}, {Stage: "writing", Rows: 8}, {Stage: "uploading", Rows: 15}, {Stage: "writing", Rows: 16}} {
		if ok, err := s.RenewExport(ctx, claimed, p); err != nil || !ok {
			t.Fatal(p, ok, err)
		}
	}
	if p := read(first).Progress; p == nil || p.Stage != "uploading" || p.Rows != 15 {
		t.Fatal("regressed", p)
	}
	s.Cache.Del(ctx, key(first)+":lease")
	next, err := s.ClaimExport(ctx, sc.Tenant)
	if err != nil || next.Attempt != 2 || next.Progress.Rows != 0 || next.ID != first.ID || next.Token == claimed.Token {
		t.Fatal("reclaim", next, err)
	}
	if ok, err := s.RenewExport(ctx, claimed, domain.ExportProgress{Stage: "writing", Rows: 123}); err != nil || ok {
		t.Fatal("stale heartbeat", err)
	}
	if _, err = s.FinishExport(ctx, claimed, true); !errors.Is(err, domain.ErrExportLease) {
		t.Fatal("stale upload", err)
	}
	next.Progress = &domain.ExportProgress{Stage: "uploading", Rows: 19}
	ready, err := s.FinishExport(ctx, next, true)
	if err != nil || ready.Status != "ready" || read(first).Progress.Rows != 19 || *ready.Storage != next.ObjectKey() {
		t.Fatal(ready, err)
	}
	page, err := s.ListExportResults(ctx, sc, 0)
	if err != nil || !page.Active || len(page.Results) != 1 || page.Results[0].Task != first.ID {
		t.Fatal(page, err)
	}
	for i := 1; i <= 3; i++ {
		current, err := s.ClaimExport(ctx, sc.Tenant)
		if err != nil || current.ID != third.ID || current.Attempt != i {
			t.Fatal(current, err)
		}
		s.Cache.Del(ctx, key(current)+":lease")
	}
	if v, err := s.ClaimExport(ctx, sc.Tenant); v.ID != "" || err != nil {
		t.Fatal(v, err)
	}
	failed := read(third)
	if failed.Status != "failed" || failed.Progress != nil {
		t.Fatal(failed)
	}
	retry, err := failed.Retry(sc.Account, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.SaveExport(ctx, retry, third.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.Cache.LLen(ctx, "dify:log_export_queue:{"+sc.Tenant+"}").Val(); n != 1 {
		t.Fatal("duplicate", n)
	}
	page, err = s.ListExportResults(ctx, sc, 0)
	if err != nil || !page.Active || len(page.Results) != 1 || page.Results[0].Task != first.ID {
		t.Fatal(page, err)
	}
	s.Cache.Del(ctx, key(retry))
	last := save()
	if v, err := s.ClaimExport(ctx, sc.Tenant); v.ID != "" || err != nil {
		t.Fatal(v, err)
	}
	if v, err := s.ClaimExport(ctx, sc.Tenant); v.ID != last.ID || err != nil {
		t.Fatal("orphan blocks queue", v, err)
	}
}
