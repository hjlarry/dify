package main

import (
	"context"
	"errors"
	"flag"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"io"
	"log/slog"
	"strings"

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

func runQdrantIndex(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	field := f.String("field", "metadata.doc_id", "keyword field to index on existing collections")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || strings.TrimSpace(*field) == "" {
		return errors.New("expected a Qdrant payload field")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	bindings, err := (&repo.Store{Pool: conn.PG}).QdrantIndexCollections(ctx)
	if err != nil {
		return err
	}
	client := knowledge.QdrantStore()
	var indexed, missing, failed int
	for _, name := range bindings {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		ok, err := client.AddKeywordIndex(ctx, name, *field)
		switch {
		case err != nil:
			failed++
			logger.Error("failed to index Qdrant collection", "collection", name, "err", err)
		case !ok:
			missing++
			logger.Warn("missing Qdrant collection", "collection", name)
		default:
			indexed++
		}
	}
	logger.Info("Qdrant keyword index", "field", *field, "indexed", indexed, "missing", missing, "failed", failed)
	if failed > 0 {
		return errors.New("failed to index one or more Qdrant collections")
	}
	return nil
}
