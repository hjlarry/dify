package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/crypto"
)

func runDeploymentKey(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("deployment credential initialization takes no arguments")
	}
	vault, err := crypto.OpenKeyVault()
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.New(conn.PG, cfg.StoragePath)
	store.Keys.Vault = vault
	if vault == nil {
		store.Keys.Objects, err = blob.Open(ctx, cfg.StoragePath)
		if err != nil {
			return err
		}
	}
	if err = store.ProvisionDeploymentKey(ctx, repo.NewSessions(conn.Redis, cfg.RedisPrefix)); err != nil {
		return errors.New("deployment credential key initialization failed")
	}
	logger.InfoContext(ctx, "Deployment credential key is initialized.")
	return nil
}
