package workflow

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
)

// Keep a per-period marker as well as a renewable lease. Different worker
// start times must not issue duplicate scans, and a slow scan may span ticks.
func (s *Service) scanSandboxUsage(ctx context.Context, cache *redis.Client, key string, interval time.Duration, at time.Time) error {
	lease, err := db.TryLease(ctx, cache, key, 30*time.Second)
	if err != nil || lease == nil {
		return err
	}
	defer lease.Release()
	slot := strconv.FormatInt(at.UnixNano()/int64(interval), 10)
	claimed, err := cache.SetNX(lease.Context, key+":"+slot, "1", 2*interval).Result()
	if err != nil || !claimed {
		return err
	}
	return s.AgentInspector.CollectSandboxUsage(lease.Context, s.Metering.Project)
}

func (s *Service) RunSandboxMetering(ctx context.Context, cache *redis.Client, prefix string, interval time.Duration, logger *slog.Logger) error {
	if !s.Metering.Enabled {
		return nil
	}
	if interval < time.Second || !metering.ValidProject(s.Metering.Project) || s.AgentInspector == nil {
		logger.Warn("skipping sandbox usage schedule; check Agent connection, project and interval")
		return nil
	}
	key := "go:agent:sandbox-usage:" + s.Metering.Project
	if prefix != "" {
		key = prefix + ":" + key
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := s.scanSandboxUsage(ctx, cache, key, interval, time.Now()); err != nil && ctx.Err() == nil {
				logger.Warn("sandbox usage scan failed")
			}
		}
	}
}
