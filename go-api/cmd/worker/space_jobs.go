package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/langgenius/dify/go-api/internal/knowledge/adapter"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
)

func checkSpaceEnvironment() error {
	for _, key := range []string{"KNOWLEDGE_FS_BACKGROUND_DATABASE_URL", "DIFY_INNER_API_URL", "DIFY_INNER_API_KEY"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			return errors.New("KnowledgeFS background work requires " + key)
		}
	}
	switch strings.TrimSpace(os.Getenv("DEPLOYMENT_EDITION")) {
	case "", "ENTERPRISE":
	case "CLOUD":
		if strings.TrimSpace(os.Getenv("BILLING_API_URL")) == "" || strings.TrimSpace(os.Getenv("BILLING_API_SECRET_KEY")) == "" {
			return errors.New("KnowledgeFS Cloud scheduling requires billing URL and secret key")
		}
	default:
		return errors.New("KnowledgeFS executor supports CLOUD and ENTERPRISE editions")
	}
	return nil
}

// The optional executor is supplied by the external KnowledgeFS deployment.
// Each queue gets a private process only when it first receives work.
func runSpaceJobs(ctx context.Context, cfg config.SpaceBackground, jobs *repo.SpaceJobs, ownsSchedules bool, logger *slog.Logger) error {
	if err := checkSpaceEnvironment(); err != nil {
		return err
	}
	queues := map[string]*adapter.SpaceEngine{}
	for _, queue := range domain.SpaceOperations() {
		queues[queue] = nil
	}
	if jobs.Cloud {
		queues[domain.SpacePriorityQueue] = nil
	}
	group, work := errgroup.WithContext(ctx)
	for queue := range queues {
		engine, err := adapter.NewSpaceEngine(work, cfg.Engine)
		if err != nil {
			return err
		}
		queues[queue] = engine
	}
	worker := usecase.SpaceWorker{Jobs: jobs, Logger: logger, Timeout: cfg.Timeout, Heartbeat: db.DeliveryLease / 3}
	for queue, engine := range queues {
		group.Go(func() error {
			defer engine.Close()
			return worker.Run(work, queue, engine)
		})
	}
	if ownsSchedules {
		group.Go(func() error {
			schedule := db.Periodic{Cache: jobs.Cache, Prefix: jobs.Prefix, Logger: logger}
			return schedule.Run(work, "go:knowledge-fs:sweeps", cfg.Interval, func(ctx context.Context) error {
				return jobs.Sweeps(ctx, cfg.Interval)
			})
		})
	}
	return group.Wait()
}
