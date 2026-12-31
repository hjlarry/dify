package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/repo"
	sources "github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func runTransformSources(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	environment := f.String("environment", "", "online (default) or offline")
	dry := f.Bool("dry-run", false, "validate without changing credentials or contacting the plugin marketplace")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected datasource argument")
	}
	if err := promptOperator(ctx, os.Stdin, help, operatorField{label: "Environment [online]", value: environment}); err != nil {
		return err
	}
	mode := cmp.Or(*environment, "online")
	if mode != "online" && mode != "offline" {
		return errors.New("expected online or offline")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.OpenStorage(ctx, cfg); err != nil {
		return err
	}
	job := sources.SourceMigration{Store: &knowledge.Store{Pool: conn.PG}, Vault: repo.Vault{Pool: conn.PG, Keys: conn.CredentialKeys(cfg)}}
	if market := migrationMarketplace(cfg); mode == "online" && !*dry && market != nil {
		_, enterprise, err := httpclient.New(cfg)
		if err != nil {
			return err
		}
		daemon, err := adapter.New(cfg.PluginDaemonURL, cfg.PluginDaemonKey, cfg.PluginDaemonTimeout)
		if err != nil {
			return err
		}
		defer daemon.Close()
		svc := usecase.Service{Auth: &accounts.Console{Config: cfg, Enterprise: enterprise}, Store: &repo.Store{Pool: conn.PG, Cache: conn.Redis, Prefix: cfg.RedisPrefix}, Daemon: daemon, Packages: market}
		versions := map[string]string{}
		job.Install = func(ctx context.Context, tenant, plugin string) error {
			id, loaded := versions[plugin]
			if !loaded {
				manifest, err := resolveMigrationPackages(ctx, []string{plugin}, market)
				if err != nil {
					return err
				}
				id = manifest.Packages[plugin]
				versions[plugin] = id
				if id == "" {
					logger.Warn("no marketplace package resolved, migrating credentials only", "plugin", plugin)
				}
			}
			if id == "" {
				return nil
			}
			return svc.EnsureMigrationPlugin(ctx, tenant, plugin, id)
		}
	}
	report, err := job.Run(ctx, *dry)
	logger.Info("datasource credentials", "dry_run", *dry, "notion", report.Notion, "firecrawl", report.Firecrawl, "jina", report.Jina, "skipped", report.Skipped, "failed_groups", report.Failed)
	return err
}
