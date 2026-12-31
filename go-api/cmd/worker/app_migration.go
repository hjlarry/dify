package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"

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
