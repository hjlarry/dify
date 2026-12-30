package workflow

import (
	"context"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/metering"
)

func (s *Service) RunSandboxMetering(ctx context.Context, cache *redis.Client, prefix string, interval time.Duration, logger *slog.Logger) error {
	if !s.Metering.Enabled {
		return nil
	}
	if interval < time.Second || !metering.ValidProject(s.Metering.Project) || s.AgentInspector == nil {
		logger.Warn("skipping sandbox usage schedule; check Agent connection, project and interval")
		return nil
	}
	jobs := db.Periodic{Cache: cache, Prefix: prefix, Logger: logger}
	return jobs.Run(ctx, "go:agent:sandbox-usage:"+s.Metering.Project, interval, func(work context.Context) error {
		return s.AgentInspector.CollectSandboxUsage(work, s.Metering.Project)
	})
}
