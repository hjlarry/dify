package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/app/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runAppMaintenance(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New(command + " takes no arguments")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	if command == "convert-to-agent-apps" {
		apps, conversations, err := store.ConvertLegacyAgents(ctx)
		logger.InfoContext(ctx, "Converted legacy Agent apps", "apps", apps, "conversations", conversations)
		return err
	}
	result, err := store.RepairSites(ctx)
	logger.InfoContext(ctx, "Missing application sites", "created", result.Created, "skipped", result.Skipped, "failed", result.Failed)
	return err
}
