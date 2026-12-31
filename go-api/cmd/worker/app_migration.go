package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/app/usecase"

	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func writeMigrationJSON(ctx context.Context, path string, overwrite bool, v any) error {
	write := func(w io.Writer) error {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(v)
	}
	if path == "" {
		return write(os.Stdout)
	}
	err := writeOperatorFile(ctx, path, nil, overwrite, write)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("output file already exists: %s", path)
	}
	return err
}

func runAppMigrationTemplate(ctx context.Context, _ config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	path := f.String("output", "", "write the template to this file instead of stdout")
	overwrite := f.Bool("overwrite", false, "replace an existing file")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if err := writeMigrationJSON(ctx, *path, *overwrite, migration.Template()); err != nil {
		return err
	}
	if *path != "" {
		logger.Info("migration template written", "path", *path)
	}
	return nil
}

func runMigrationExport(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	input := f.String("input", "", "JSON export selection")
	output := f.String("output", "", "destination migration package")
	overwrite := f.Bool("overwrite", false, "replace an existing package")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *input == "" || *output == "" {
		return errors.New("expected --input and --output")
	}
	raw, err := os.ReadFile(*input)
	if err != nil {
		return err
	}
	selection, err := migration.ParseSelection(raw)
	if err != nil {
		return err
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	if b.Storage.PG == nil {
		return errors.New("app migration requires PostgreSQL")
	}
	prepared, err := b.Apps.PrepareMigration(ctx, selection)
	if err != nil {
		return err
	}
	return saveMigrationExport(ctx, b, prepared, selection.Additional, *output, *overwrite)
}

func saveMigrationExport(ctx context.Context, b *backend.Backend, prepared usecase.MigrationExport, additional migration.Tools, path string, overwrite bool) error {
	p, report, err := b.Apps.FinishMigrationExport(ctx, b.Providers, prepared, additional)
	if err != nil {
		return err
	}
	if err := writeMigrationJSON(ctx, path, overwrite, p); err != nil {
		return err
	}
	fmt.Printf("Output written to %s\noutput: %s\nsource scope: %s\nselected apps: %d\ninclude secrets: %t\n", path, path, p.Metadata.SourceScope, len(p.Workflows), p.Metadata.Secrets)
	printMigrationReport(os.Stdout, report)
	return nil
}

func printMigrationReport(out io.Writer, report migration.Report) {
	counts := map[string]int{}
	for _, r := range report {
		counts[r.Kind+" "+r.Status]++
	}
	for _, key := range slices.Sorted(maps.Keys(counts)) {
		fmt.Fprintf(out, "%s: %d\n", key, counts[key])
	}
	for _, r := range report {
		if r.Message != "" {
			fmt.Fprintf(out, "%s %s: %s\n", r.Kind, r.ID, r.Message)
		}
	}
}
