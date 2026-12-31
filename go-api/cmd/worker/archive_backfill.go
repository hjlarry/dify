package main

import (
	"context"
	"flag"
	"io"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const archiveBackfillCommand = "backfill-workflow-run-archive-bundles"

func parseArchiveBackfill(args []string, help io.Writer) (archive.Backfill, error) {
	var o archive.Backfill
	f := flag.NewFlagSet(archiveBackfillCommand, flag.ContinueOnError)
	f.SetOutput(help)
	tenants := f.String("tenant-ids", "", "comma-separated tenant UUIDs")
	prefixes := f.String("tenant-prefixes", "", "comma-separated hex digits")
	f.IntVar(&o.Year, "year", 0, "archive year")
	f.IntVar(&o.Month, "month", 0, "month within the selected year")
	f.IntVar(&o.Limit, "limit", 0, "maximum manifests")
	f.BoolVar(&o.Dry, "dry-run", false, "inspect manifests without catalog updates")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	set := map[string]bool{}
	f.Visit(func(x *flag.Flag) { set[x.Name] = true })
	if f.NArg() != 0 || set["year"] && o.Year == 0 || set["month"] && o.Month == 0 || set["limit"] && o.Limit == 0 {
		return o, archive.ErrScope
	}
	var err error
	if set["tenant-ids"] {
		o.Tenants, err = archiveScope(*tenants, false)
		if err != nil {
			return o, err
		}
	}
	if set["tenant-prefixes"] {
		o.Prefixes, err = archiveScope(*prefixes, true)
		if err != nil {
			return o, err
		}
	}
	if !o.Valid() {
		return o, archive.ErrScope
	}
	return o, nil
}

func runArchiveBackfill(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	o, err := parseArchiveBackfill(args, help)
	if err != nil {
		return err
	}
	a, closeStore, err := openArchiver(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer closeStore()
	if len(o.Tenants)+len(o.Prefixes) == 0 {
		logger.WarnContext(ctx, "scanning all tenants in workflow-runs/v2")
	}
	r, err := a.Backfill(ctx, o)
	logger.InfoContext(ctx, "workflow archive backfill", "command", command, "dry_run", o.Dry, "complete", err == nil,
		"manifests_found", r.Found, "bundles_processed", r.Processed, "bundles_upserted", r.Upserted, "bundles_failed", r.Failed,
		"runs", r.Runs, "rows", r.Rows, "archive_bytes", r.Bytes)
	return err
}
