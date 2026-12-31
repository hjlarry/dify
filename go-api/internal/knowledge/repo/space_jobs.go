package repo

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

type SpaceJobs struct {
	Cache   *redis.Client
	Prefix  string
	Cloud   bool
	Timeout time.Duration
}

func (s *SpaceJobs) queue(name string) db.DeliveryQueue {
	prefix := "go:knowledge-fs:" + name
	if s.Prefix != "" {
		prefix = s.Prefix + ":" + prefix
	}
	return db.DeliveryQueue{Cache: s.Cache, Prefix: prefix}
}

func (s *Store) sourceFinishes() db.DeliveryQueue {
	return (&SpaceJobs{Cache: s.Cache, Prefix: s.Prefix}).queue("source-finish")
}

func (s *Store) EnqueueSourceFinish(ctx context.Context, f domain.SourceFinish) error {
	if !f.Valid() || f.Attempts != 0 {
		return domain.ErrProductRequest
	}
	return s.sourceFinishes().Schedule(ctx, f.ID(), f, time.Now())
}

func (s *Store) ClaimSourceFinish(ctx context.Context) (*domain.SourceFinish, error) {
	var f domain.SourceFinish
	receipt, err := s.sourceFinishes().Claim(ctx, &f, func(id string) bool { return f.Valid() && f.ID() == id })
	if err != nil || receipt == "" {
		return nil, err
	}
	f.Receipt = receipt
	return &f, nil
}

func (s *Store) SettleSourceFinish(ctx context.Context, f domain.SourceFinish, retry bool) error {
	var delay time.Duration
	if retry && f.Attempts < 300 {
		delay = 2 * time.Second
		f.Attempts++
	}
	return s.sourceFinishes().Settle(ctx, f.ID(), f.Receipt, f, delay)
}

func (s *SpaceJobs) Ready(ctx context.Context) error {
	if s.Cache == nil {
		return db.ErrDelivery
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return s.Cache.Ping(check).Err()
}

func (s *SpaceJobs) Publish(ctx context.Context, p domain.SpacePublication) error {
	if !p.Delivery.Valid() {
		return domain.ErrSpaceLocator
	}
	at, err := p.Due(time.Now())
	if err != nil {
		return err
	}
	job := domain.SpaceJob{ID: p.Delivery.ID, Operation: "delivery", Delivery: &p.Delivery}
	return s.queue(p.Queue(s.Cloud)).Schedule(ctx, job.ID, job, at)
}

// An operation is a short-lived wakeup for a database-backed sweep. The
// wakeup expires even though an already-started execution may keep its lease
// for the full timeout. Never replay missed ticks after a worker outage.
func (s *SpaceJobs) Sweeps(ctx context.Context, interval time.Duration) error {
	if s.Cache == nil {
		return db.ErrDelivery
	}
	lifetime := max(30*time.Second, 2*interval)
	expires := time.Now().Add(lifetime).UnixMilli()
	_, err := s.Cache.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for op, queue := range domain.SpaceOperations() {
			job := domain.SpaceJob{ID: uuid.NewString(), Operation: op, Expires: expires}
			if err := s.queue(queue).Stage(ctx, pipe, job.ID, job, lifetime+s.Timeout); err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

func (s *SpaceJobs) Claim(ctx context.Context, name string) (domain.SpaceJob, bool, error) {
	q := s.queue(name)
	for {
		var job domain.SpaceJob
		token, err := q.Claim(ctx, &job, func(id string) bool { return job.Valid(id, name, s.Cloud) })
		if err != nil || token == "" {
			return domain.SpaceJob{}, false, err
		}
		if job.Expires > 0 && job.Expires <= time.Now().UnixMilli() {
			if err := q.Settle(ctx, job.ID, token, nil, 0); err != nil {
				return domain.SpaceJob{}, false, err
			}
			continue
		}
		job.Receipt, job.Queue = token, name
		return job, true, nil
	}
}

func (s *SpaceJobs) Renew(ctx context.Context, j domain.SpaceJob) error {
	return s.queue(j.Queue).Renew(ctx, j.ID, j.Receipt)
}

func (s *SpaceJobs) Settle(ctx context.Context, j domain.SpaceJob, retry time.Duration) error {
	if retry > 0 {
		// Keep retrying transport failures. The external wire accepts attempts only through 100000.
		j.Retries = min(j.Retries+1, 99999)
	}
	return s.queue(j.Queue).Settle(ctx, j.ID, j.Receipt, j, retry)
}

func (s *Store) misses() db.DeliveryQueue {
	return (&SpaceJobs{Cache: s.Cache, Prefix: s.Prefix}).queue("workflow-misses")
}
func (s *Store) EnqueueMiss(ctx context.Context, j domain.MissJob) error {
	if !j.Valid() || j.Retries != 0 {
		return domain.ErrSpaceRequest
	}
	return s.misses().Enqueue(ctx, j.Event.EventID, j, 24*time.Hour)
}
func (s *Store) ClaimMiss(ctx context.Context) (*domain.MissJob, error) {
	var j domain.MissJob
	receipt, err := s.misses().Claim(ctx, &j, func(id string) bool { return j.Valid() && j.Event.EventID == id })
	if err != nil || receipt == "" {
		return nil, err
	}
	j.Receipt = receipt
	return &j, nil
}
func (s *Store) SettleMiss(ctx context.Context, j domain.MissJob, retry bool) error {
	var delay time.Duration
	if retry && j.Retries < 3 {
		delay = 30 * time.Second << j.Retries
		j.Retries++
	}
	return s.misses().Settle(ctx, j.Event.EventID, j.Receipt, j, delay)
}
