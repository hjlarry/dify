package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func runKeyReset(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	yes := f.Bool("yes", false, "confirm irreversible removal of custom provider and tool records across every workspace")
	dry := f.Bool("dry-run", false, "count workspaces without changing keys or providers")
	recoverOnly := f.Bool("recover-only", false, "finish committed local key publication without another reset")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *recoverOnly && (*yes || *dry) {
		return errors.New("use --recover-only by itself")
	}
	if cfg.Edition != "COMMUNITY" && cfg.Edition != "ENTERPRISE" {
		return errors.New("key reset is only available on self-hosted installations")
	}
	if !*yes && !*dry && !*recoverOnly {
		if err := confirmOperator(ctx, os.Stdin, help, "Reset all workspace keys and permanently remove custom model providers, model bindings and built-in, API and MCP tool records? Other encrypted data may become unreadable."); err != nil {
			return err
		}
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	if !*dry {
		if err = conn.OpenStorage(ctx, cfg); err != nil {
			return err
		}
	}
	v := repo.Vault{Pool: conn.PG, Keys: conn.CredentialKeys(cfg)}
	if *recoverOnly {
		n, err := v.RecoverWorkspaceKeys(ctx)
		if err != nil {
			return errors.New("workspace key recovery failed, verify local key storage before restarting writers")
		}
		logger.InfoContext(ctx, "verified workspace keys", "recovered", n)
		return nil
	}
	report, err := v.ResetWorkspaceKeys(ctx, *dry)
	if err != nil {
		return errors.New("workspace key reset incomplete, check storage and database before resuming, use --recover-only for local keys")
	}
	logger.InfoContext(ctx, "workspace key reset", "workspaces", report.Workspaces, "dry_run", *dry, "recovered_previous_reset", report.Recovered)
	return nil
}
