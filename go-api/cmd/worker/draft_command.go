package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/retention"
)

const orphanDraftCommand = "cleanup-orphaned-draft-variables"

type draftOptions struct {
	batch      int32
	max        int
	force, dry bool
}

func parseDraftCleanup(args []string, help io.Writer) (draftOptions, error) {
	var o draftOptions
	f := flag.NewFlagSet(orphanDraftCommand, flag.ContinueOnError)
	f.SetOutput(help)
	batch := f.Int("batch-size", 1000, "maximum draft variables per batch")
	f.IntVar(&o.max, "max-apps", 0, "stop after this many apps")
	f.BoolVar(&o.force, "force", false, "skip confirmation")
	f.BoolVar(&o.force, "f", false, "skip confirmation")
	f.BoolVar(&o.dry, "dry-run", false, "show affected app counts without changes")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	var limited bool
	f.Visit(func(x *flag.Flag) {
		if x.Name == "max-apps" {
			limited = true
		}
	})
	if f.NArg() != 0 || *batch <= 0 || *batch > 1<<31-1 || limited && o.max < 1 {
		return o, errors.New("invalid draft cleanup arguments")
	}
	o.batch = int32(*batch)
	return o, nil
}

func confirmOperator(in io.Reader, out io.Writer, prompt string) error {
	if _, err := fmt.Fprint(out, prompt, " [y/N] "); err != nil {
		return err
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && err != io.EOF {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return nil
	default:
		return errors.New("operation cancelled")
	}
}

func runDraftCleanup(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	o, err := parseDraftCleanup(args, help)
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	d := retention.Drafts{Pool: conn.PG}
	apps, err := d.Orphans(ctx)
	if err != nil {
		return err
	}
	var vars, files int64
	for _, app := range apps {
		vars += app.Variables
		files += app.Files
	}
	logger.InfoContext(ctx, "orphaned draft variables", "apps", len(apps), "variables", vars, "file_references", files, "dry_run", o.dry)
	if o.dry {
		for _, app := range apps[:min(10, len(apps))] {
			logger.InfoContext(ctx, "orphaned app", "app_id", app.App, "variables", app.Variables, "file_references", app.Files)
		}
		return nil
	}
	if len(apps) == 0 {
		return nil
	}
	if o.max > 0 && o.max < len(apps) {
		apps = apps[:o.max]
	}
	if !o.force {
		err = confirmOperator(os.Stdin, help, fmt.Sprintf("Remove orphaned variables and their private files from %d apps?", len(apps)))
		if err != nil {
			return err
		}
	}
	d.Objects, err = blob.Open(ctx, cfg.StoragePath)
	if err != nil {
		return err
	}
	key := command
	if cfg.RedisPrefix != "" {
		key = cfg.RedisPrefix + ":" + key
	}
	lease, err := db.TryLease(ctx, conn.Redis, key, 2*time.Minute)
	if err != nil {
		return err
	}
	if lease == nil {
		return errors.New("another draft cleanup is running")
	}
	defer lease.Release()
	var deleted, removed int64
	var first error
	for _, app := range apps {
		if err = lease.Context.Err(); err != nil {
			return err
		}
		r, err := d.Clean(lease.Context, app.App, o.batch)
		removed += r.Files
		deleted += r.Variables
		if err != nil {
			logger.ErrorContext(ctx, "orphaned draft cleanup incomplete", "app_id", app.App, "deleted", r.Variables)
			if first == nil {
				first = err
			}
		}
	}
	logger.InfoContext(ctx, "orphaned draft cleanup", "complete", first == nil, "apps", len(apps), "deleted", deleted, "files_deleted", removed)
	return first
}
