package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/adapter"
	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/migrations"
)

const (
	archiveCommand     = "archive-workflow-runs"
	archivePlanCommand = "archive-workflow-runs-plan"
	tenantPrefixes     = "0123456789abcdef"
)

func archiveScope(raw string, prefix bool) ([]string, error) {
	var list []string
	for _, s := range strings.Split(raw, ",") {
		id := strings.ToLower(strings.TrimSpace(s))
		if prefix {
			if len(id) != 1 || !strings.Contains(tenantPrefixes, id) {
				return nil, errors.New("expected comma-separated hexadecimal tenant prefixes")
			}
		} else if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
			return nil, errors.New("expected comma-separated tenant UUIDs")
		}
		list = append(list, id)
	}
	slices.Sort(list)
	return slices.Compact(list), nil
}

func archiveTime(text string) (time.Time, error) {
	if stamp, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return stamp.UTC(), nil
	}
	return cleanupTime(text)
}

func parseArchive(command string, args []string, now time.Time, help io.Writer) (usecase.ArchiveScan, error) {
	var scan usecase.ArchiveScan
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	before := f.Int("before-days", 90, "select runs older than this many days")
	from := f.Int("from-days-ago", 0, "inclusive lower bound in days ago")
	to := f.Int("to-days-ago", 0, "exclusive upper bound in days ago")
	start := f.String("start-from", "", "inclusive start date or UTC timestamp")
	end := f.String("end-before", "", "exclusive end date or UTC timestamp")
	var ids, prefixes string
	var batch int
	var deleteAfter bool
	w := &scan.Window
	w.Shards = 1
	if command == archivePlanCommand {
		f.Bool("include-archived", false, "plans always include archived rows")
	} else {
		f.StringVar(&ids, "tenant-ids", "", "comma-separated tenant UUIDs")
		f.StringVar(&prefixes, "tenant-prefixes", "", "comma-separated hex digits")
		f.IntVar(&batch, "batch-size", 10000, "maximum runs per page")
		f.IntVar(&scan.Workers, "workers", 1, "concurrent workspace months")
		f.IntVar(&scan.Limit, "limit", 0, "maximum eligible runs")
		f.IntVar(&w.Shard, "run-shard-index", 0, "zero-based shard")
		f.IntVar(&w.Shards, "run-shard-total", 1, "number of shards (1-16)")
		f.BoolVar(&scan.Dry, "dry-run", false, "measure Parquet bundles without writes")
		f.BoolVar(&deleteAfter, "delete-after-archive", false, "unsupported for V2")
	}
	if err := f.Parse(args); err != nil {
		return scan, err
	}
	if f.NArg() != 0 {
		return scan, errors.New("unexpected archive arguments")
	}
	set := map[string]bool{}
	f.Visit(func(x *flag.Flag) { set[x.Name] = true })
	if deleteAfter {
		return scan, errors.New("archive does not delete source rows")
	}
	if set["tenant-ids"] && set["tenant-prefixes"] {
		return scan, errors.New("choose tenant IDs or prefixes")
	}
	var err error
	if set["tenant-ids"] {
		scan.Tenants, err = archiveScope(ids, false)
	}
	if set["tenant-prefixes"] {
		scan.Prefixes, err = archiveScope(prefixes, true)
	}
	if err != nil {
		return scan, err
	}
	if command == archiveCommand {
		if batch < 1 || batch > 1<<31-1 || scan.Workers < 1 || set["limit"] && scan.Limit <= 0 {
			return scan, errors.New("invalid archive batch, workers or limit")
		}
		scan.Batch = int32(batch)
		if set["run-shard-index"] != set["run-shard-total"] {
			return scan, errors.New("specify shard index and total together")
		}
	}
	now = now.UTC().Truncate(time.Microsecond)
	maxDays := int((now.Unix() - (time.Time{}).Unix()) / 86400)
	absolute := set["start-from"] || set["end-before"]
	relative := set["from-days-ago"] || set["to-days-ago"]
	if absolute && relative || set["before-days"] && (absolute || relative) {
		return scan, errors.New("choose a single archive window")
	}
	switch {
	case absolute:
		if *start != "unbounded" {
			if w.Start, err = archiveTime(*start); err != nil {
				return scan, err
			}
		}
		if w.End, err = archiveTime(*end); err != nil {
			return scan, err
		}
	case relative:
		if !set["from-days-ago"] || !set["to-days-ago"] || *from <= *to || *to < 0 || *from > maxDays {
			return scan, errors.New("provide ordered nonnegative day offsets")
		}
		w.Start = now.AddDate(0, 0, -*from)
		w.End = now.AddDate(0, 0, -*to)
	default:
		if *before < 0 || *before > maxDays {
			return scan, errors.New("invalid archive cutoff")
		}
		w.End = now.AddDate(0, 0, -*before)
	}
	if !w.Valid() || w.Start.Year() < 1 {
		return scan, errors.New("invalid archive window or shard")
	}
	return scan, nil
}

func openArchiver(ctx context.Context, cfg config.Config, storage bool) (usecase.Archiver, func(), error) {
	var a usecase.Archiver
	if cfg.DatabaseURL == "" {
		return a, nil, errors.New("DATABASE_URL is required for workflow archives")
	}
	a.Edition = cfg.Edition
	if cfg.Edition == "CLOUD" {
		billing, _, err := httpclient.New(cfg)
		if err != nil {
			return a, nil, err
		}
		a.Billing = billing
	}
	var files adapter.ArchiveFiles
	if storage {
		var err error
		files.Bundles, err = blob.OpenArchive(ctx, os.Getenv("ARCHIVE_STORAGE_ARCHIVE_BUCKET"))
		if err != nil {
			return a, nil, err
		}
	}
	a.Files = files
	conn, err := db.Open(ctx, cfg)
	if err != nil {
		return a, nil, err
	}
	if err = migrations.Apply(ctx, conn.PG, migrations.Check); err != nil {
		conn.Close()
		return a, nil, err
	}
	a.Store = &repo.Store{Pool: conn.PG, Cache: conn.Redis, Prefix: cfg.RedisPrefix}
	return a, conn.Close, nil
}

func runArchive(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	scan, err := parseArchive(command, args, time.Now(), help)
	if err != nil {
		return err
	}
	a, closeStore, err := openArchiver(ctx, cfg, command == archiveCommand && !scan.Dry)
	if err != nil {
		return err
	}
	defer closeStore()
	if command == archivePlanCommand {
		plan, err := a.Plan(ctx, scan.Window)
		if err != nil {
			return err
		}
		start, end, _ := strings.Cut(scan.Window.Campaign(), "_")
		var out strings.Builder
		fmt.Fprintf(&out, "fixed_archive_window=%s,%s\n", start, end)
		out.WriteString("tenant_prefix,total_tenants,workflow_runs,workflow_node_executions,paid_tenants,unpaid_tenants\n")
		for _, key := range []byte(tenantPrefixes) {
			row := plan[key]
			fmt.Fprintf(&out, "%c,%d,%d,%d,%d,%d\n", key, row.Paid+row.Unpaid, row.Runs, row.Nodes, row.Paid, row.Unpaid)
		}
		_, err = io.WriteString(os.Stdout, out.String())
		return err
	}
	r, err := a.Archive(ctx, scan)
	logger.InfoContext(ctx, "workflow archive", "campaign", scan.Window.Campaign(), "shard", scan.Window.ShardName(), "dry_run", scan.Dry, "complete", err == nil,
		"scanned", r.Scanned, "unpaid", r.Unpaid, "existing", r.Existing, "reconciled", r.Reconciled, "bundles", r.Bundles, "runs", r.Runs, "rows", r.Rows, "archive_bytes", r.Bytes)
	return err
}
