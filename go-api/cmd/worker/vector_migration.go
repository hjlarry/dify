package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runMetadataMigration(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("old-metadata-migration takes no arguments")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	out, err := usecase.MigrateLegacyMetadata(ctx, &repo.Store{Pool: conn.PG})
	logger.Info("legacy metadata migration", "datasets", out.Datasets, "fields_added", out.Fields, "bindings_added", out.Bindings)
	return err
}
