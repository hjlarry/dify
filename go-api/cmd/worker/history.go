package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

func cleanHistory(ctx context.Context, b *backend.Backend, c config.HistoryCleanup, now time.Time, logger *slog.Logger, kind commercial.HistoryKind) error {
	auth := b.Console.Auth
	policy, err := commercial.NewHistoryPolicy(ctx, auth.Config.Edition, auth.SaaS, c.GraceDays)
	if err != nil {
		return err
	}
	h := retention.History{Pool: b.Storage.PG, Policy: policy, Before: now.UTC().AddDate(0, 0, -c.Days), Batch: c.Batch, MaxInterval: c.MaxInterval}
	var r retention.Result
	label := "message retention"
	switch kind {
	case commercial.WorkflowHistory:
		r, err = h.CleanWorkflowRuns(ctx)
		label = "workflow retention"
	case commercial.MessageHistory:
		r, err = h.CleanMessages(ctx)
	default:
		return errors.New("unknown history cleanup task")
	}
	logger.InfoContext(ctx, label, "scanned", r.Scanned, "deleted", r.Deleted, "complete", err == nil)
	return err
}

func cleanRunLogs(ctx context.Context, b *backend.Backend, c config.RunLogCleanup, now time.Time, logger *slog.Logger) error {
	h := retention.History{Pool: b.Storage.PG, Before: now.UTC().AddDate(0, 0, -c.Days), Batch: c.Batch}
	r, err := h.CleanRunLogs(ctx, c.Workflows)
	logger.InfoContext(ctx, "precise workflow log cleanup", "scanned", r.Scanned, "deleted", r.Deleted, "complete", err == nil)
	return err
}
