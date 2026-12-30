package repo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

const archiveQueue = "go:workflow_run_archive_downloads"

func (s *Store) archiveKey(tenant, id string) string {
	return s.cacheKey("workflow_run_archive_download:" + tenant + ":" + id)
}

func readArchiveTask(raw, tenant, id string) archive.Task {
	var t archive.Task
	if raw == "" || json.Unmarshal([]byte(raw), &t) != nil || !t.Valid(tenant, id, time.Now()) {
		return archive.Task{}
	}
	return t
}

func (s *Store) ArchiveDownloads(ctx context.Context, tenant string, ids []string) (map[string]archive.Task, error) {
	tasks := make(map[string]archive.Task)
	if len(ids) == 0 {
		return tasks, nil
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = s.archiveKey(tenant, id)
	}
	values, err := s.Cache.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	for i, value := range values {
		raw, _ := value.(string)
		if t := readArchiveTask(raw, tenant, ids[i]); t.ID != "" {
			tasks[t.ID] = t
		}
	}
	return tasks, nil
}

// The task cache is shared with 1.21.1. Keep the original task lock for
// compatibility and compare the value before publishing a job atomically.
var saveArchiveTask = redis.NewScript(`
if (redis.call('GET',KEYS[1]) or '')~=ARGV[1] then return 0 end
if ARGV[5]=='' then
 redis.call('ZREM',KEYS[2],ARGV[4])
else
 redis.call('ZADD',KEYS[2],ARGV[5],ARGV[4])
end
redis.call('SET',KEYS[1],ARGV[2],'PX',ARGV[3])
return 1`)

var errArchiveChanged = errors.New("archive task lease lost")

func (s *Store) updateArchive(ctx context.Context, tenant, id string, change func(archive.Task, time.Time) (archive.Task, bool)) (archive.Task, error) {
	var empty archive.Task
	key := s.archiveKey(tenant, id)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	for {
		lease, err := db.TryLease(ctx, s.Cache, key+":lock", 30*time.Second)
		if err != nil {
			return empty, err
		}
		if lease != nil {
			defer lease.Release()
			ctx = lease.Context
			break
		}
		select {
		case <-ctx.Done():
			return empty, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	raw, err := s.Cache.Get(ctx, key).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return empty, err
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	old := readArchiveTask(raw, tenant, id)
	task, write := change(old, now)
	if !write {
		// A still-fresh legacy task can predate the Go queue. Adopt it at
		// the normal retry deadline without postponing an existing job.
		if task.Status == archive.Pending || task.Status == archive.Processing {
			err := s.Cache.ZAddNX(ctx, s.cacheKey(archiveQueue), redis.Z{Member: tenant + ":" + id, Score: float64(task.Updated.Add(2 * time.Minute).UnixMilli())}).Err()
			if err != nil {
				return empty, err
			}
		}
		return task, nil
	}
	b, err := json.Marshal(task)
	if err != nil {
		return empty, err
	}
	ttl := time.Until(task.Expires).Milliseconds()
	if ttl <= 0 {
		return empty, errArchiveChanged
	}
	var due any = ""
	switch task.Status {
	case archive.Pending:
		due = now.UnixMilli()
	case archive.Processing:
		due = now.UnixMilli()
		if old.Execution != task.Execution {
			due = now.Add(2 * time.Minute).UnixMilli()
		}
	}
	saved, err := saveArchiveTask.Run(ctx, s.Cache, []string{key, s.cacheKey(archiveQueue)}, raw, b, ttl, tenant+":"+id, due).Int64()
	if err != nil {
		return empty, err
	}
	if saved != 1 {
		return empty, errArchiveChanged
	}
	return task, nil
}

func (s *Store) QueueArchive(ctx context.Context, tenant, actor string, m archive.Month) (archive.Task, error) {
	return s.updateArchive(ctx, tenant, m.DownloadID(tenant), func(old archive.Task, now time.Time) (archive.Task, bool) {
		return m.Queue(tenant, actor, old, now)
	})
}

func (s *Store) ClaimArchive(ctx context.Context, expected archive.Task) (archive.Task, error) {
	return s.updateArchive(ctx, expected.Tenant, expected.ID, func(t archive.Task, now time.Time) (archive.Task, bool) {
		if t.ID == "" || t.Job != expected.Job || t.Execution != expected.Execution || t.Status != archive.Pending && t.Status != archive.Processing {
			return archive.Task{}, false
		}
		return t.Claim(now), true
	})
}

func (s *Store) FinishArchive(ctx context.Context, next archive.Task) error {
	result, err := s.updateArchive(ctx, next.Tenant, next.ID, func(t archive.Task, now time.Time) (archive.Task, bool) {
		if t.Status != archive.Processing || t.Job != next.Job || t.Execution != next.Execution || next.Status != archive.Ready && next.Status != archive.Failed {
			return archive.Task{}, false
		}
		return next, true
	})
	if err == nil && result.ID == "" {
		return errArchiveChanged
	}
	return err
}

// A stopped worker leaves the item in the sorted set. A second worker can
// recover the claim after the deadline, subject to the shared month lease.
var discardArchive = redis.NewScript(`
if (redis.call('GET',KEYS[1]) or '')==ARGV[1] then
 return redis.call('ZREM',KEYS[2],ARGV[2])
end
return 0`)

func (s *Store) DueArchives(ctx context.Context) ([]archive.Task, error) {
	key := s.cacheKey(archiveQueue)
	jobs, err := s.Cache.ZRangeByScore(ctx, key, &redis.ZRangeBy{Min: "-inf", Max: strconv.FormatInt(time.Now().UnixMilli(), 10), Count: 32}).Result()
	if err != nil {
		return nil, err
	}
	var tasks []archive.Task
	for _, job := range jobs {
		tenant, id, _ := strings.Cut(job, ":")
		taskKey := s.archiveKey(tenant, id)
		raw, err := s.Cache.Get(ctx, taskKey).Result()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, err
		}
		t := readArchiveTask(raw, tenant, id)
		if t.Status == archive.Pending || t.Status == archive.Processing {
			tasks = append(tasks, t)
			continue
		}
		if err := discardArchive.Run(ctx, s.Cache, []string{taskKey, key}, raw, job).Err(); err != nil {
			return nil, err
		}
	}
	return tasks, nil
}

func (s *Store) WithArchiveMonth(ctx context.Context, m archive.WorkspaceMonth, work func(context.Context, func() bool) error) (bool, error) {
	key := s.cacheKey(fmt.Sprintf("workflow_run_archive_month:%s:%s", m.Tenant, m.Period))
	lease, err := db.TryLease(ctx, s.Cache, key, 2*time.Minute)
	if err != nil || lease == nil {
		return false, err
	}
	defer lease.Release()
	return true, work(lease.Context, lease.Renew)
}
