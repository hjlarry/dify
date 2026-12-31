package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"slices"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

const freeLogCommand = "clear-free-plan-tenant-expired-logs"

type freeLogOptions struct {
	tenants  []string
	batch    int32
	before   time.Time
	dry, all bool
}

func parseFreeLogs(args []string, now time.Time, help io.Writer) (freeLogOptions, error) {
	var o freeLogOptions
	f := flag.NewFlagSet(freeLogCommand, flag.ContinueOnError)
	f.SetOutput(help)
	days := f.Int("days", 30, "age cutoff in days")
	batch := f.Int("batch", 100, "rows per backup page")
	add := func(raw string) error {
		ids, err := archiveScope(raw, false)
		if err != nil {
			return err
		}
		o.tenants = append(o.tenants, ids...)
		return nil
	}
	f.Func("tenant_ids", "tenant UUIDs (repeatable)", add)
	f.Func("tenant-ids", "tenant UUIDs (repeatable)", add)
	f.BoolVar(&o.all, "all-tenants", false, "scan all workspaces in the historical cleanup window")
	f.BoolVar(&o.dry, "dry-run", false, "preview selected rows without storage or database writes")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	if f.NArg() != 0 || *days < 0 || *days > 3652058 || *batch < 1 || *batch > 1<<31-1 {
		return o, errors.New("invalid free-plan history window or batch")
	}
	if o.all == (len(o.tenants) > 0) {
		return o, errors.New("choose --tenant_ids or --all-tenants")
	}
	o.before = now.UTC().AddDate(0, 0, -*days)
	if o.before.Year() < 1 {
		return o, errors.New("invalid history cutoff")
	}
	o.batch = int32(*batch)
	slices.Sort(o.tenants)
	o.tenants = slices.Compact(o.tenants)
	return o, nil
}

func runFreeLogs(ctx context.Context, cfg config.Config, logger *slog.Logger, _ string, args []string, help io.Writer) error {
	now := time.Now().UTC()
	o, err := parseFreeLogs(args, now, help)
	if err != nil {
		return err
	}
	limits, err := config.LoadHistoryLimits()
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	h := retention.FreeLogs{Pool: conn.PG, Batch: o.batch, Before: o.before, Dry: o.dry}
	if !o.dry {
		h.Backups, err = blob.Open(ctx, cfg.StoragePath)
		if err != nil {
			return err
		}
		// Prevent either scheduled scan from purging the same rows before
		// the operator's backups have been verified.
		for _, key := range []string{"retention:clean_messages", "retention:clean_workflow_runs_task", "clean_workflow_runlogs_precise"} {
			lease, err := cleanupLease(ctx, conn, cfg, key, limits.LockTTL)
			if err != nil {
				return err
			}
			defer lease.Release()
			ctx = lease.Context
		}
	}
	h.Policy, err = historyPolicy(ctx, cfg, limits.GraceDays)
	if err != nil {
		return err
	}
	var scanned, skipped, failed int
	var deleted, matched, related, files int64
	var first error
	var after string
	for {
		tenants := o.tenants
		if o.all {
			tenants, err = h.Tenants(ctx, after, now)
			if err != nil {
				return err
			}
			if len(tenants) == 0 {
				break
			}
			after = tenants[len(tenants)-1]
		}
		for _, id := range tenants {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r, err := h.Clean(ctx, id)
			scanned++
			if r.Ineligible {
				skipped++
			}
			matched += r.Matched
			related += r.Related
			deleted += r.Deleted
			files += r.Files
			if err != nil {
				if first == nil {
					first = err
				}
				failed++
				logger.ErrorContext(ctx, "incomplete free-plan backup", "tenant", id, "deleted", r.Deleted, "files", r.Files)
			}
		}
		if !o.all {
			break
		}
	}
	logger.InfoContext(ctx, "free-plan history", "dry_run", o.dry, "cutoff", o.before, "scanned", scanned, "skipped", skipped, "failed", failed,
		"matched", matched, "related", related, "deleted", deleted, "files", files)
	return first
}
