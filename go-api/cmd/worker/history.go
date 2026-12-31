package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

func cleanMessages(ctx context.Context, b *backend.Backend, c config.HistoryCleanup, now time.Time, logger *slog.Logger) error {
	auth := b.Console.Auth
	policy, err := commercial.NewHistoryPolicy(ctx, auth.Config.Edition, auth.SaaS, c.GraceDays)
	if err != nil {
		return err
	}
	h := retention.History{Pool: b.Storage.PG, Policy: policy, Before: now.UTC().AddDate(0, 0, -c.Days), Batch: c.Batch, MaxInterval: c.MaxInterval}
	r, err := h.CleanMessages(ctx)
	logger.InfoContext(ctx, "message retention", "scanned", r.Scanned, "deleted", r.Deleted, "complete", err == nil)
	return err
}
