package repo_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
)

func TestArchiveTaskQueue(t *testing.T) {
	s, sc := logQueue(t)
	ctx := t.Context()
	m := archive.Month{Period: archive.Period{Year: 2025, Month: 1}, Bundles: []archive.Bundle{{Ref: archive.Ref{Shard: "a", Bundle: "one"}}}}
	const queue = "dify:go:workflow_run_archive_downloads"
	var wait sync.WaitGroup
	jobs := make(chan string, 16)
	for range cap(jobs) {
		wait.Go(func() {
			job, err := s.QueueArchive(ctx, sc.Tenant, sc.Account, m)
			if err != nil {
				t.Error(err)
				return
			}
			jobs <- job.Job
		})
	}
	wait.Wait()
	close(jobs)
	due := func(count int) []archive.Task {
		t.Helper()
		tasks, err := s.DueArchives(ctx)
		if err != nil || len(tasks) != count {
			t.Fatalf("due tasks %d %v", len(tasks), err)
		}
		return tasks
	}
	first := due(1)[0]
	for job := range jobs {
		if job == "" || job != first.Job {
			t.Fatal("duplicate job")
		}
	}
	active, err := s.ClaimArchive(ctx, first)
	if err != nil || active.Status != archive.Processing {
		t.Fatal(err, active.Status)
	}
	if stale, err := s.ClaimArchive(ctx, first); err != nil || stale.ID != "" {
		t.Fatal("stale work claimed", err)
	}
	due(0)
	member := sc.Tenant + ":" + first.ID
	s.Cache.ZAdd(ctx, queue, redis.Z{Member: member, Score: 1})
	retry, err := s.ClaimArchive(ctx, due(1)[0])
	if err != nil || retry.Job != active.Job || retry.Execution == active.Execution || retry.Attempts != 2 {
		t.Fatal("recovery", err)
	}
	if err = s.FinishArchive(ctx, active.Complete(11, time.Now())); err == nil {
		t.Fatal("late result published")
	}
	if err = s.FinishArchive(ctx, retry.Complete(12, time.Now())); err != nil {
		t.Fatal(err)
	}
	cached, err := s.ArchiveDownloads(ctx, sc.Tenant, []string{first.ID, "missing"})
	if err != nil || len(cached) != 1 || *cached[first.ID].Size != 12 {
		t.Fatal("ready cache", err)
	}
	due(0)
	if got, err := s.QueueArchive(ctx, sc.Tenant, sc.Account, m); err != nil || got.Status != archive.Ready {
		t.Fatal("lost ready", err)
	}
	// A legacy task with no corresponding Go queue entry is adopted once.
	key := "dify:workflow_run_archive_download:" + member
	raw, _ := json.Marshal(first)
	s.Cache.Set(ctx, key, raw, time.Hour)
	if got, err := s.QueueArchive(ctx, sc.Tenant, sc.Account, m); err != nil || got.Job != first.Job {
		t.Fatal("adoption", err)
	}
	due(0)
	if s.Cache.ZCard(ctx, queue).Val() != 1 {
		t.Fatal("not queued")
	}
	s.Cache.Set(ctx, key, "invalid", time.Hour)
	s.Cache.ZAdd(ctx, queue, redis.Z{Member: member, Score: 1})
	due(0)
	if s.Cache.ZCard(ctx, queue).Val() != 0 {
		t.Fatal("orphaned queue entry")
	}
}

func TestArchiveMonthLease(t *testing.T) {
	s, sc := logQueue(t)
	ctx := t.Context()
	month := archive.WorkspaceMonth{Tenant: sc.Tenant, Period: archive.Period{Year: 2026, Month: 3}}
	key := "dify:workflow_run_archive_month:" + sc.Tenant + ":2026-03"
	ok, err := s.WithArchiveMonth(ctx, month, func(ctx context.Context, renew func() bool) error {
		if !renew() || s.Cache.Exists(ctx, key).Val() != 1 {
			t.Fatal("lease not acquired")
		}
		if held, err := s.WithArchiveMonth(ctx, month, nil); err != nil || held {
			t.Fatal("double ownership")
		}
		s.Cache.Set(ctx, key, "other", time.Minute)
		if renew() || ctx.Err() == nil {
			t.Fatal("lost lease retained")
		}
		return nil
	})
	if err != nil || !ok || s.Cache.Get(ctx, key).Val() != "other" {
		t.Fatal("released a foreign lease", err)
	}
}
