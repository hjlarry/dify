package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runOrphanStorage(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	stopped := f.Bool("writers-stopped", false, "confirm file writers are stopped and operations drained")
	dry := f.Bool("dry-run", false, "list candidates without removing objects")
	force := f.Bool("force", false, "skip confirmation")
	f.BoolVar(force, "f", false, "skip confirmation")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected storage argument")
	}
	if !*stopped && !*dry {
		return errors.New("stop file writers and drain active operations before passing --writers-stopped")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.OpenStorage(ctx, cfg); err != nil {
		return err
	}
	job := usecase.StorageCleanup{Registry: &repo.Store{Pool: conn.PG}, Objects: conn.Objects}
	keys, err := job.Candidates(ctx)
	if err != nil {
		return err
	}
	for _, key := range keys {
		logger.Info("unregistered object", "key", key)
	}
	logger.Info("storage cleanup candidates", "objects", len(keys), "dry_run", *dry)
	if *dry || len(keys) == 0 {
		return nil
	}
	if !*force {
		if err = confirmOperator(ctx, os.Stdin, help, fmt.Sprintf("Permanently delete up to %d unregistered storage objects after backup?", len(keys))); err != nil {
			return err
		}
	}
	out, err := job.Remove(ctx, keys)
	logger.Info("storage cleanup", "removed", out.Removed, "new_owners", out.Kept, "failed", out.Failed)
	return err
}

func runOrphanRecords(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	dry := f.Bool("dry-run", false, "inspect orphaned file metadata without deleting records")
	force := f.Bool("force", false, "skip confirmation")
	f.BoolVar(force, "f", false, "skip confirmation")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected file cleanup argument")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.OpenStorage(ctx, cfg); err != nil {
		return err
	}
	store := repo.Store{Pool: conn.PG, Objects: conn.Objects}
	plan, err := store.OrphanRecords(ctx)
	if err != nil {
		return err
	}
	messages, uploads := plan.MessageIDs(), plan.UploadIDs()
	for _, id := range messages {
		logger.Info("dangling message file", "id", id)
	}
	for _, id := range uploads {
		logger.Info("unreferenced upload", "id", id)
	}
	logger.Info("file metadata candidates", "message_files", len(messages), "upload_files", len(uploads), "incomplete_scan", plan.Incomplete, "dry_run", *dry)
	if *dry || len(messages)+len(uploads) == 0 {
		return nil
	}
	if !*force {
		if err = confirmOperator(ctx, os.Stdin, help, fmt.Sprintf("Permanently delete up to %d message file and %d upload records after backup? Storage objects and tool records are retained.", len(messages), len(uploads))); err != nil {
			return err
		}
	}
	out, err := store.ClearOrphanRecords(ctx, plan)
	logger.Info("file metadata removed", "message_files", out.Messages, "upload_files", out.Uploads, "incomplete_scan", out.Incomplete)
	return err
}
