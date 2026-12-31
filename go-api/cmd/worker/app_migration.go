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
	"strconv"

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
	if _, err := fmt.Printf("Output written to %s\noutput: %s\nsource scope: %s\nselected apps: %d\ninclude secrets: %t\n", path, path, p.Metadata.SourceScope, len(p.Workflows), p.Metadata.Secrets); err != nil {
		return err
	}
	return printMigrationReport(os.Stdout, report)
}

func printMigrationReport(out io.Writer, report migration.Report) error {
	counts := map[string]int{}
	for _, r := range report {
		counts[r.Kind+" "+r.Status]++
	}
	for _, key := range slices.Sorted(maps.Keys(counts)) {
		if _, err := fmt.Fprintf(out, "%s: %d\n", key, counts[key]); err != nil {
			return err
		}
	}
	for _, r := range report {
		if r.Message != "" {
			if _, err := fmt.Fprintf(out, "%s %s: %s\n", r.Kind, r.ID, r.Message); err != nil {
				return err
			}
		}
	}
	return nil
}

func runMigrationImport(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	input := f.String("input", "", "v1 JSON migration package")
	target := f.String("target-tenant", "", "override the target workspace by ID or unique name")
	email := f.String("operator-email", "", "use this target workspace member instead of the earliest owner")
	ids := f.String("id-strategy", "", "override preserve-id or generate-new-id")
	conflict := f.String("conflict-strategy", "", "override fail, skip or update")
	var createToken *bool
	f.BoolFunc("create-app-api-token-on-import", "create or reuse app keys", func(value string) error {
		enabled, err := strconv.ParseBool(value)
		createToken = &enabled
		return err
	})
	f.BoolFunc("no-create-app-api-token-on-import", "leave app keys untouched", func(value string) error {
		disabled, err := strconv.ParseBool(value)
		enabled := !disabled
		createToken = &enabled
		return err
	})
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *input == "" {
		return errors.New("expected --input")
	}
	file, err := os.Open(*input)
	if err != nil {
		return err
	}
	p, err := migration.ReadPackage(file)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	opts := &p.Metadata.Import
	if *ids != "" {
		opts.IDStrategy = *ids
	}
	if *conflict != "" {
		opts.Conflict = *conflict
	}
	if createToken != nil {
		opts.CreateToken = *createToken
	}
	if err := opts.Defaults(); err != nil {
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
	res, err := b.Apps.ImportMigration(ctx, b.Providers, p, *target, *email)
	if res.Target.ID != "" {
		reportErr := printImportResult(os.Stdout, res)
		if err != nil {
			err = fmt.Errorf("import stopped, prior resource commits are retained: %w", err)
		}
		if reportErr != nil {
			return errors.Join(err, fmt.Errorf("cannot print import result, check committed resources before retrying: %w", reportErr))
		}
	}
	return err
}

func printImportResult(w io.Writer, r migration.ImportResult) error {
	if _, err := fmt.Fprintf(w, "target tenant: %s\noperator: %s\n", r.Target.Name, r.Target.Email); err != nil {
		return err
	}
	if r.CreatedTokens+r.ReusedTokens > 0 {
		if _, err := fmt.Fprintf(w, "app api tokens: %d created, %d reused\n", r.CreatedTokens, r.ReusedTokens); err != nil {
			return err
		}
	}
	if len(r.IDs) > 0 {
		if _, err := fmt.Fprintf(w, "resource references resolved: %d\n", len(r.IDs)); err != nil {
			return err
		}
		for _, m := range r.Mappings() {
			label := m.Kind
			if m.Name != "" {
				label += " " + m.Name
			}
			if _, err := fmt.Fprintf(w, "- %s: %s -> %s\n", label, m.Source, m.Target); err != nil {
				return err
			}
		}
	}
	return printMigrationReport(w, r.Report)
}
