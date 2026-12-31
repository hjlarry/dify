package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"golang.org/x/sync/errgroup"
)

func readPluginInventory(ctx context.Context, path string, visit func(domain.PluginInventory, []byte) error) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	r := bufio.NewReader(file)
	for line := 1; ; line++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := r.ReadBytes('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		if len(b) == 0 {
			return nil
		}
		var row domain.PluginInventory
		if json.Unmarshal(b, &row) != nil || row.Tenant == "" || row.Plugins == nil {
			return fmt.Errorf("invalid plugin inventory at line %d", line)
		}
		if err := visit(row, b); err != nil {
			return err
		}
	}
}

func runPluginInventory(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	output := f.String("output_file", "plugins.jsonl", "append workspace plugin IDs to this JSONL file")
	workers := f.Int("workers", 10, "concurrent workspace reads")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *workers < 1 || *output == "" {
		return errors.New("expected a filename and positive worker count")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	s := repo.Store{Pool: conn.PG}
	count := 0
	err = publishOperatorFile(ctx, *output, nil, func(w io.Writer) error {
		enc := json.NewEncoder(w)
		// The release appends per run. Preserve existing records, including a
		// final line without a newline, before publishing the new scan.
		if info, err := os.Lstat(*output); err == nil {
			if !info.Mode().IsRegular() {
				return errors.New("inventory output must be a regular file")
			}
			if err = readPluginInventory(ctx, *output, func(_ domain.PluginInventory, b []byte) error {
				if b[len(b)-1] != '\n' {
					b = append(b, '\n')
				}
				_, err := w.Write(b)
				return err
			}); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return s.WalkMigrationTenants(ctx, time.Now(), func(tenants []string) error {
			results := make([]domain.PluginInventory, len(tenants))
			group, work := errgroup.WithContext(ctx)
			group.SetLimit(min(*workers, len(tenants)))
			for i, tenant := range tenants {
				group.Go(func() error {
					inventory, err := s.PluginInventory(work, tenant)
					if err != nil {
						return fmt.Errorf("extract plugins for workspace %s: %w", tenant, err)
					}
					results[i] = inventory
					return nil
				})
			}
			if err := group.Wait(); err != nil {
				return err
			}
			for _, record := range results {
				if err := enc.Encode(record); err != nil {
					return err
				}
				count++
			}
			return nil
		})
	})
	if err == nil {
		logger.InfoContext(ctx, "Plugin inventory written", "tenants", count, "output", *output)
	}
	return err
}

func runProviderMigration(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	dry := f.Bool("dry-run", false, "count legacy provider IDs without changing data")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected provider migration argument")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	stats, err := store.MigrateProviderIDs(ctx, *dry)
	logger.InfoContext(ctx, "Provider ID migration", "dry_run", *dry, "candidates", stats.Candidates, "changes", stats.Changed, "invalid", stats.Invalid, "first_invalid", stats.FirstInvalid)
	if err != nil {
		return err
	}
	if stats.Invalid > 0 && !*dry {
		return errors.New("invalid provider IDs left unchanged")
	}
	return nil
}
