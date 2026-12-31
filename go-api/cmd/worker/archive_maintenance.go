package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

const (
	archiveDeleteCommand  = "delete-archived-workflow-runs"
	archiveRestoreCommand = "restore-workflow-runs"
)

type archiveMaintenanceOptions struct {
	usecase.HistoryOptions
	runID  string
	sample bool
}

func parseArchiveMaintenance(command string, args []string, help io.Writer) (archiveMaintenanceOptions, error) {
	var o archiveMaintenanceOptions
	o.Restore = command == archiveRestoreCommand
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	run := f.String("run-id", "", "single V1 workflow run UUID")
	month := f.String("target-month", "", "catalog month YYYY-MM")
	tenants := f.String("tenant-ids", "", "comma-separated tenant UUIDs")
	cursor := f.String("after-catalog-id", "", "exclusive cursor from the same scope")
	limit := f.Int("limit", 100, "maximum bundles per page")
	f.BoolVar(&o.Dry, "dry-run", false, "verify without changing source data or markers")
	var shard, workers, sample int
	var skip bool
	if o.Restore {
		f.IntVar(&workers, "workers", 1, "bundle restores use one worker")
	} else {
		f.IntVar(&shard, "run-shard-index", 0, "zero-based shard index")
		f.IntVar(&o.Shards, "run-shard-total", 0, "shard count (1-16)")
		f.BoolVar(&o.All, "all-pages", false, "process pages through the end of the scope")
		f.IntVar(&sample, "restore-sample-interval", 0, "preview a restore after N V1 deletions (one run per invocation)")
		f.BoolVar(&skip, "skip-bad-archives", false, "accept V1 batch option, single-run errors still stop the command")
	}
	if err := f.Parse(args); err != nil {
		return o, err
	}
	set := map[string]bool{}
	f.Visit(func(x *flag.Flag) { set[x.Name] = true })
	if f.NArg() != 0 || *limit < 1 || *limit > 1<<31-1 || sample < 0 || skip && !set["run-id"] || o.Restore && workers < 1 {
		return o, errors.New("invalid archive maintenance options")
	}
	p := &o.Page
	p.Limit = int32(*limit)
	var err error
	if set["tenant-ids"] {
		p.Tenants, err = archiveScope(*tenants, false)
		if err != nil {
			return o, err
		}
	}
	if set["run-id"] {
		if set["target-month"] || set["after-catalog-id"] || set["run-shard-index"] || set["run-shard-total"] || o.All {
			return o, errors.New("cannot combine --run-id with V2 catalog options")
		}
		id, err := uuid.Parse(*run)
		if err != nil {
			return o, errors.New("--run-id requires a UUID")
		}
		o.runID = id.String()
		o.sample = sample == 1 && !o.Dry
		return o, nil
	}
	stamp, err := time.Parse("2006-01", *month)
	if err != nil || stamp.Year() < 1 {
		return o, errors.New("--target-month requires YYYY-MM for V2 bundles")
	}
	p.Year, p.Month = stamp.Year(), int(stamp.Month())
	if set["after-catalog-id"] {
		id, err := uuid.Parse(*cursor)
		if err != nil {
			return o, errors.New("--after-catalog-id requires a UUID from the same scope")
		}
		p.After = id.String()
	}
	if set["run-shard-index"] || set["run-shard-total"] {
		if !set["run-shard-index"] || o.Shards < 1 || o.Shards > 16 || shard < 0 || shard >= o.Shards {
			return o, errors.New("set both a valid --run-shard-index and --run-shard-total")
		}
		p.Shard = archive.Window{Shard: shard, Shards: o.Shards}.ShardName()
	}
	return o, nil
}

func runArchiveMaintenance(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	o, err := parseArchiveMaintenance(command, args, help)
	if err != nil {
		return err
	}
	a, closeStore, err := openArchiver(ctx, cfg, true)
	if err != nil {
		return err
	}
	defer closeStore()
	if o.runID != "" {
		n, err := a.ChangeLegacy(ctx, o.runID, o.Page.Tenants, o.Restore, o.Dry)
		logger.InfoContext(ctx, "legacy workflow archive", "command", command, "run_id", o.runID, "dry_run", o.Dry, "complete", err == nil, "rows", n)
		if err == nil && o.sample {
			n, err = a.ChangeLegacy(ctx, o.runID, o.Page.Tenants, true, true)
			logger.InfoContext(ctx, "legacy workflow restore sample", "run_id", o.runID, "complete", err == nil, "rows", n)
		}
		return err
	}
	r, err := a.Maintain(ctx, o.HistoryOptions)
	logger.InfoContext(ctx, "workflow archive maintenance", "command", command, "target_month", o.Page.Period.String(), "shard", o.Page.Shard,
		"dry_run", o.Dry, "complete", err == nil, "pages", r.Pages, "bundles", r.Bundles, "unchanged", r.Unchanged, "reconciled", r.Reconciled,
		"runs", r.Runs, "rows", r.Rows, "archive_bytes", r.Bytes, "next_catalog_id", r.After, "preview_next_catalog_id", r.PreviewAfter, "failed_catalog_id", r.Failed)
	return err
}
