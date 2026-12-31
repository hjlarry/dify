package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	accounts "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type missingPackages struct {
	Tenant  string   `json:"tenant_id"`
	Missing []string `json:"plugin_not_exist"`
}

type pluginInstallReport struct {
	Missing []missingPackages `json:"not_installed"`
	Failed  []string          `json:"plugin_install_failed"`
}

// Freeze and validate the whole input before the first registry request.
// Repeated inventories append rows, so combine them before starting workers.
func loadPluginInstall(ctx context.Context, path string) ([]domain.PluginInventory, []string, error) {
	workspaces := map[string]domain.PluginIDs{}
	all := domain.PluginIDs{}
	err := readPluginInventory(ctx, path, func(row domain.PluginInventory, _ []byte) error {
		id, err := uuid.Parse(row.Tenant)
		if err != nil {
			return errors.New("invalid plugin inventory workspace")
		}
		tenant := id.String()
		if workspaces[tenant] == nil {
			workspaces[tenant] = domain.PluginIDs{}
		}
		for _, plugin := range row.Plugins {
			if !domain.ValidPluginID(plugin) {
				return domain.ErrPluginIdentity
			}
			workspaces[tenant][plugin] = struct{}{}
			all[plugin] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	rows := make([]domain.PluginInventory, 0, len(workspaces))
	for _, tenant := range slices.Sorted(maps.Keys(workspaces)) {
		rows = append(rows, workspaces[tenant].Inventory(tenant))
	}
	return rows, slices.Sorted(maps.Keys(all)), nil
}

func runInstallPlugins(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	input := f.String("input_file", "plugins.jsonl", "workspace plugin inventory")
	output := f.String("output_file", "installed_plugins.jsonl", "JSON installation report")
	workers := f.Int("workers", 100, "concurrent workspace installations")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *workers < 1 {
		return errors.New("expected a positive worker count")
	}
	if err := pluginFilePaths(*input, *output); err != nil {
		return err
	}
	if info, err := os.Lstat(*output); err == nil && !info.Mode().IsRegular() {
		return errors.New("plugin report must be a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	market := migrationMarketplace(cfg)
	if market == nil {
		return errors.New("marketplace disabled, bulk installation is unavailable")
	}
	rows, ids, err := loadPluginInstall(ctx, *input)
	if err != nil {
		return err
	}
	_, enterprise, err := httpclient.New(cfg)
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG, Cache: conn.Redis, Prefix: cfg.RedisPrefix}
	tenants := make([]string, 0, len(rows))
	for _, row := range rows {
		tenants = append(tenants, row.Tenant)
	}
	if err = store.CheckPluginMigrationTargets(ctx, tenants); err != nil {
		return errors.New("could not verify all inventory workspaces")
	}
	daemon, err := adapter.New(cfg.PluginDaemonURL, cfg.PluginDaemonKey, cfg.PluginDaemonTimeout)
	if err != nil {
		return err
	}
	defer daemon.Close()
	svc := usecase.Service{Auth: &accounts.Console{Config: cfg, Enterprise: enterprise}, Store: &store, Daemon: daemon, Packages: market}
	report := pluginInstallReport{Missing: []missingPackages{}, Failed: []string{}}
	err = publishOperatorFile(ctx, *output, nil, func(w io.Writer) error {
		manifest, err := resolveMigrationPackages(ctx, ids, market)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var absent []string
			for _, name := range row.Plugins {
				if manifest.Packages[name] == "" {
					absent = append(absent, name)
				}
			}
			if len(absent) > 0 {
				report.Missing = append(report.Missing, missingPackages{Tenant: row.Tenant, Missing: absent})
			}
		}
		failed, err := svc.InstallPluginMigration(ctx, rows, manifest.Packages, *workers)
		if err != nil {
			return err
		}
		report.Failed = append(report.Failed, failed...)
		return json.NewEncoder(w).Encode(report)
	})
	if err != nil {
		return err
	}
	logger.InfoContext(ctx, "Plugin migration finished", "workspaces", len(tenants), "unresolved_workspaces", len(report.Missing), "failed_plugins", len(report.Failed))
	if len(report.Failed) != 0 {
		return errors.New("plugin installation failed, inspect the report")
	}
	return nil
}
