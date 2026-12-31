package db

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Periodic coordinates interval jobs across worker processes. A slot marker
// deduplicates different start times. The lease protects scans spanning slots.
type Periodic struct {
	Cache        *redis.Client
	Prefix       string
	Logger       *slog.Logger
	RunAtStartup bool
	LeaseTTL     time.Duration
}

func (p Periodic) runSlot(ctx context.Context, name string, interval time.Duration, at time.Time, job func(context.Context) error) error {
	key := name
	if p.Prefix != "" {
		key = p.Prefix + ":" + key
	}
	ttl := p.LeaseTTL
	if ttl == 0 {
		ttl = 30 * time.Second
	}
	lease, err := TryLease(ctx, p.Cache, key, ttl)
	if err != nil || lease == nil {
		return err
	}
	defer lease.Release()
	slot := strconv.FormatInt(at.UnixNano()/int64(interval), 10)
	claimed, err := p.Cache.SetNX(lease.Context, key+":"+slot, "1", 2*interval).Result()
	if err != nil || !claimed {
		return err
	}
	return job(lease.Context)
}

func (p Periodic) Run(ctx context.Context, name string, interval time.Duration, job func(context.Context) error) error {
	if p.Cache == nil || name == "" || interval < time.Second || job == nil {
		return errors.New("invalid periodic job configuration")
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	run := func() {
		if err := p.runSlot(ctx, name, interval, time.Now(), job); err != nil && ctx.Err() == nil {
			// Database and provider errors can contain credential values.
			p.Logger.WarnContext(ctx, "periodic job failed", "job", name)
		}
	}
	if p.RunAtStartup && ctx.Err() == nil {
		run()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
			run()
		}
	}
}

// RunCalendar shares a lease across workers for each calendar job. Include
// the current minute on startup. A second worker or a restart in that
// minute will find the same Redis slot marker.
func (p Periodic) RunCalendar(ctx context.Context, name string, next func(time.Time) (time.Time, error), job func(context.Context) error) error {
	if p.Cache == nil || name == "" || next == nil || job == nil {
		return errors.New("invalid calendar job configuration")
	}
	after := time.Now().Truncate(time.Minute).Add(-time.Minute)
	for {
		at, err := next(after)
		if err != nil || !at.After(after) {
			return errors.New("invalid schedule for " + name)
		}
		timer := time.NewTimer(time.Until(at))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			if err = p.runSlot(ctx, name, time.Minute, at, job); err != nil && ctx.Err() == nil {
				p.Logger.WarnContext(ctx, "calendar job failed", "job", name)
			}
			after = time.Now()
		}
	}
}
