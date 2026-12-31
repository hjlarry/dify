package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const accountBackfillCommand = "backfill-account-normalized-email"

func runAccountBackfill(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	batch := f.Int("batch-size", 1000, "accounts per page")
	apply := f.Bool("apply", false, "write normalized addresses")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *batch < 1 || *batch > 1<<31-1 {
		return errors.New("expected a positive account batch size")
	}
	db, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	report, err := repo.New(db.PG, cfg.StoragePath).BackfillAccountEmails(ctx, int32(*batch), *apply)
	if err != nil {
		return err
	}
	groups := 0
	for i, row := range report.Duplicates {
		if i == 0 || row.Normalized != report.Duplicates[i-1].Normalized {
			groups++
		}
		logger.InfoContext(ctx, "duplicate stored email", "group", groups, "normalized_email", row.Normalized, "account_id", row.ID, "email", row.Email, "status", row.Status)
	}
	logger.InfoContext(ctx, "account email normalization", "dry_run", !*apply, "scanned", report.Scanned, "changed", report.Changed, "skipped", report.Skipped, "duplicate_groups", groups)
	return nil
}
