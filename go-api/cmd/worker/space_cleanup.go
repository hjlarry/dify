package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runCleanupStatus(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	tenant := f.String("tenant-id", "", "workspace UUID")
	request := f.String("request-id", "", "cleanup request UUID")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || uuid.Validate(*tenant) != nil || uuid.Validate(*request) != nil {
		return errors.New("expected --tenant-id and --request-id UUIDs")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	return outputEvidence(store.CleanupStatus(ctx, *tenant, *request))
}
