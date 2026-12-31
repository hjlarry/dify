package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"strings"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/knowledge"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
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

func runVectorMigration(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	scope := f.String("scope", "all", "knowledge or all")
	dry := f.Bool("dry-run", false, "validate source points without embedding or writing indexes")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *scope != "knowledge" && *scope != "all" {
		return errors.New("expected --scope knowledge or all")
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	target := b.Knowledge.SpaceBackend
	if _, ok := b.Knowledge.Vectors[target].(domain.MigrationIndex); !ok || target == "tidb_on_qdrant" {
		return errors.New("unsupported VECTOR_STORE for legacy knowledge migration")
	}
	store, ok := b.Knowledge.Store.(usecase.VectorMigrationStore)
	if !ok {
		return errors.New("knowledge repository does not support vector migration")
	}
	out, err := b.Knowledge.MigrateVectors(ctx, store, *dry, func(e usecase.VectorMigrationEvent) {
		logger.Info("dataset vector migration", "tenant", e.Tenant, "dataset", e.Dataset, "source", e.Source, "target", e.Target, "stage", e.Stage, "points", e.Points)
	})
	logger.Info("vector migration", "dry_run", *dry, "scanned", out.Scanned, "skipped", out.Skipped, "migrated", out.Migrated, "failed", out.Failed, "points", out.Points)
	return err
}
