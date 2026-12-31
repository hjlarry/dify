package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runStorageMigration(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	var paths []string
	f.Func("path", "source directory prefix, repeatable", func(path string) error { paths = append(paths, path); return nil })
	source := f.String("source", "opendal", "opendal or local")
	overwrite := f.Bool("overwrite", false, "replace existing destination objects")
	dry := f.Bool("dry-run", false, "scan without copying or updating metadata")
	force := f.Bool("force", false, "skip confirmation and switch verified uploads even on partial failure")
	f.BoolVar(force, "f", false, "skip confirmation")
	update := f.Bool("update-db", true, "switch upload metadata for verified copies")
	f.BoolFunc("no-update-db", "leave database unchanged", func(v string) error { b, err := strconv.ParseBool(v); *update = !b; return err })
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected storage migration argument")
	}
	origin, target, err := blob.OpenMigration(ctx, strings.ToLower(*source), cfg.StoragePath)
	if err != nil {
		return err
	}
	logger.Info("object migration", "source", origin.Kind(), "destination", target.Kind(), "overwrite", *overwrite, "dry_run", *dry, "update_db", *update)
	operator := newOperatorConsole(os.Stdin, help)
	if !*force && !*dry {
		if err := operator.confirm(ctx, "Copy selected objects including any private keys to the configured destination?"); err != nil {
			return err
		}
	}
	var store *repo.Store
	if *update && !*dry {
		conn, err := maintenanceDB(ctx, cfg)
		if err != nil {
			return err
		}
		defer conn.Close()
		store = &repo.Store{Pool: conn.PG}
	}
	job := usecase.StorageMigration{Source: origin, Target: target, DryRun: *dry, Overwrite: *overwrite}
	out, err := job.Copy(ctx, paths)
	logger.Info("object migration result", "total", out.Total, "copied", out.Copied, "skipped", out.Skipped, "failed", len(out.Failed), "dry_run", *dry)
	if err != nil {
		return err
	}
	var failures error
	if len(out.Failed) > 0 {
		for _, key := range out.Failed {
			logger.Error("object migration failed", "key", key)
		}
		failures = fmt.Errorf("%d storage objects failed to migrate", len(out.Failed))
	}
	if store != nil && len(out.UploadKeys) > 0 {
		if failures != nil && !*force {
			if err = operator.confirm(ctx, "Some objects failed. Update metadata for verified upload copies only?"); err != nil {
				return errors.Join(failures, err)
			}
		}
		n, err := store.MarkUploadsMigrated(ctx, origin.Kind(), target.Kind(), out.UploadKeys)
		if err != nil {
			return errors.Join(failures, err)
		}
		logger.Info("upload storage types switched", "updated", n)
	}
	return failures
}
