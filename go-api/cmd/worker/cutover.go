package main

import (
	"context"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Use a dedicated read-only connection. No consumers, app integrations,
// migrations or broker clients should be initialized by an offline audit.
func checkDatabase(ctx context.Context, url string, logger *slog.Logger) error {
	if url == "" {
		return errors.New("DATABASE_URL is required for database reconciliation")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	conn, err := pgx.ConnectConfig(ctx, cfg.ConnConfig)
	if err != nil {
		return errors.New("cannot connect to cutover database")
	}
	defer func() { _ = conn.Close(ctx) }()
	var w sqlc.CutoverWorkRow
	err = pgx.BeginTxFunc(ctx, conn, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SET LOCAL search_path TO pg_catalog, public"); err != nil {
			return err
		}
		var err error
		w, err = sqlc.New(tx).CutoverWork(ctx)
		return err
	})
	if err != nil {
		return err
	}
	logger.Info("cutover database inventory", "work", w)
	if w.LegacyScheduled+w.LegacyRunning+w.LegacyPaused+w.GoRunning+w.InvalidJobs+w.UncertainEffects+w.DetachedPauses+
		w.UnownedTriggers+w.ActiveCalls+w.UnownedDocuments+w.LiveMessageTasks != 0 {
		return errors.New("database work requires reconciliation before cutover")
	}
	return nil
}
