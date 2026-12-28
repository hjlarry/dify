package main

import (
	"cmp"
	"context"
	"errors"
	"golang.org/x/sync/errgroup"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	err := run(ctx, config.LoadFromEnv(), logger)
	stop()
	if err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("worker failed to start or stopped unexpectedly", "err", err)
		os.Exit(1)
	}
	logger.Info("go-worker stopped cleanly")
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	if cfg.DatabaseURL == "" || cfg.RedisURL == "" || cfg.SecretKey == "" {
		return errors.New("DATABASE_URL, REDIS_URL and SECRET_KEY are required for the worker")
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	n, _ := strconv.Atoi(cmp.Or(os.Getenv("CELERY_WORKER_CONCURRENCY"), os.Getenv("CELERY_WORKER_AMOUNT")))
	worker := usecase.Worker{Service: b.Knowledge, Logger: logger, Parallelism: max(1, n)}
	logger.Info("go-worker starting", "edition", cfg.Edition, "parallelism", worker.Parallelism)
	graphs := b.Workflows.Worker()
	graphs.Parallelism = worker.Parallelism
	graphs.Drain = cfg.ShutdownTimeout
	group, work := errgroup.WithContext(ctx)
	group.Go(func() error { return worker.Run(work) })
	group.Go(func() error { return graphs.Run(work) })
	err = group.Wait()
	if errors.Is(err, context.Canceled) && ctx.Err() != nil {
		return nil
	}
	return err
}
