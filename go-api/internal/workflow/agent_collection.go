package workflow

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (s *Service) CollectAgentResources(ctx context.Context) (int, error) {
	if s.AgentResources == nil {
		return 0, domain.ErrAgentUnavailable
	}
	if _, err := s.Runs.QueueAgentCollection(ctx); err != nil {
		return 0, err
	}
	count := 0
	var failed error
	for range 256 {
		// The lease is five minutes. Reserve the final minute for takeover
		// after a stalled request, a worker exit or an uncertain commit.
		attempt, cancel := context.WithTimeout(ctx, 4*time.Minute)
		job, ok, err := s.Runs.ClaimAgentCollection(attempt)
		if !ok {
			cancel()
			return count, errors.Join(failed, err)
		}
		if err == nil {
			err = job.Release(attempt, s.AgentResources)
		}
		if err == nil {
			err = s.Runs.FinishAgentCollection(attempt, job)
		}
		cancel()
		if err == nil {
			count++
		} else {
			failed = errors.Join(failed, err)
		}
		if ctx.Err() != nil {
			return count, ctx.Err()
		}
	}
	return count, failed
}

func (s *Service) RunAgentCollection(ctx context.Context, logger *slog.Logger) error {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	for {
		n, err := s.CollectAgentResources(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Warn("retired Agent resources remain pending", "completed", n)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}
