package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"strconv"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

func runPluginUpgradeBackfill(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	var tenants []string
	seen := map[string]bool{}
	f.Func("tenant-id", "target workspace UUID (repeatable, overrides --limit)", func(raw string) error {
		id, err := uuid.Parse(raw)
		if err != nil {
			return err
		}
		if !seen[id.String()] {
			tenants = append(tenants, id.String())
			seen[id.String()] = true
		}
		return nil
	})
	limit := int32(-1)
	f.Func("limit", "maximum candidate workspaces", func(raw string) error {
		n, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || n < 0 {
			return errors.New("expected a nonnegative count")
		}
		limit = int32(n)
		return nil
	})
	interval := f.Int("batch-size", 500, "progress interval, zero disables progress reports")
	dry := f.Bool("dry-run", false, "count candidates only")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected backfill argument")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	explicit := len(tenants) > 0
	count := int64(len(tenants))
	if !explicit {
		count, err = store.CountUpgradeCandidates(ctx, limit)
		if err != nil {
			return err
		}
	}
	logger.InfoContext(ctx, "Plugin upgrade backfill", "candidates", count, "dry_run", *dry)
	if *dry || count == 0 {
		return nil
	}
	daemon, err := adapter.New(cfg.PluginDaemonURL, cfg.PluginDaemonKey, cfg.PluginDaemonTimeout)
	if err != nil {
		return err
	}
	plugins := usecase.Service{Daemon: daemon}
	var done, backfilled, created, normalized, skipped, failed int64
	report := func(message string) {
		logger.InfoContext(ctx, message, "processed", done, "backfilled", backfilled, "created_rows", created, "normalized", normalized, "skipped", skipped, "failed", failed)
	}
	after := ""
	for done < count {
		if !explicit {
			tenants, err = store.UpgradeCandidates(ctx, after, int32(min(1000, count-done)))
			if err != nil {
				return err
			}
			if len(tenants) == 0 {
				break
			}
		}
		for _, tenant := range tenants {
			if err := ctx.Err(); err != nil {
				return err
			}
			after = tenant
			done++
			n, split, e := backfillPluginTenant(ctx, &store, &plugins, tenant, logger)
			if e != nil {
				failed++
				logger.ErrorContext(ctx, "Plugin upgrade backfill failed", "tenant", tenant, "err", e)
			} else {
				if n > 0 {
					backfilled++
					created += int64(n)
				} else if !split {
					skipped++
				}
				if split {
					normalized++
				}
			}
			if *interval > 0 && done%int64(*interval) == 0 {
				report("Plugin upgrade backfill progress")
			}
		}
	}
	report("Plugin upgrade backfill complete")
	if failed > 0 {
		return errors.New("one or more plugin upgrade policies could not be backfilled")
	}
	return ctx.Err()
}

func backfillPluginTenant(ctx context.Context, store *repo.Store, plugins *usecase.Service, tenant string, logger *slog.Logger) (int, bool, error) {
	rows, err := store.UpgradePolicies(ctx, tenant)
	if err != nil {
		return 0, false, err
	}
	var installed map[string]string
	if rows.NeedsCatalog() {
		catalog, err := plugins.PluginCatalog(ctx, tenant)
		if err != nil {
			return 0, false, err
		}
		installed = make(map[string]string, len(catalog))
		for _, plugin := range catalog {
			installed[plugin.Plugin] = plugin.Category
		}
		for _, id := range rows.UnknownPlugins(installed) {
			logger.WarnContext(ctx, "Omitting unknown plugin from legacy list", "tenant", tenant, "plugin", id)
		}
	}
	n, err := store.BackfillUpgrades(ctx, tenant, rows, installed)
	return n, rows.NeedsCatalog(), err
}
