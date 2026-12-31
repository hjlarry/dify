package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/outbound"
	"github.com/langgenius/dify/go-api/internal/provider/adapter"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"golang.org/x/sync/errgroup"
)

type pluginManifest struct {
	Packages map[string]string `json:"plugins"`
	Missing  []string          `json:"plugin_not_exist"`
}

func migrationMarketplace(cfg config.Config) *adapter.Packages {
	if !cfg.Marketplace {
		return nil
	}
	return &adapter.Packages{HTTP: outbound.NewClient(120 * time.Second), MarketplaceURL: cfg.MarketplaceAPIURL}
}

func pluginFilePaths(input, output string) error {
	a, err := filepath.Abs(input)
	if err != nil {
		return err
	}
	b, err := filepath.Abs(output)
	if err != nil {
		return err
	}
	if input == "" || output == "" || a == b {
		return errors.New("use distinct plugin inventory and result files")
	}
	return nil
}

// Resolve each plugin once, even if it appears in several workspaces.
// 1.21.1 reports missing manifests, offline mode and lookup failures in the
// same list. Cancellation and malformed input must not publish a result.
func resolvePluginManifest(ctx context.Context, input string, market *adapter.Packages) (pluginManifest, error) {
	var ids []string
	seen := map[string]bool{}
	err := readPluginInventory(ctx, input, func(row domain.PluginInventory, _ []byte) error {
		for _, id := range row.Plugins {
			if !domain.ValidPluginID(id) {
				return domain.ErrPluginIdentity
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		return nil
	})
	if err != nil {
		return pluginManifest{}, err
	}
	return resolveMigrationPackages(ctx, ids, market)
}

func resolveMigrationPackages(ctx context.Context, ids []string, market *adapter.Packages) (pluginManifest, error) {
	versions := make([]string, len(ids))
	if market != nil {
		var g errgroup.Group
		g.SetLimit(10)
		for i, id := range ids {
			if ctx.Err() != nil {
				break
			}
			g.Go(func() error {
				rows, err := market.Latest(ctx, []string{id})
				if err == nil && len(rows) == 1 {
					versions[i] = rows[0].Identifier
				}
				return ctx.Err()
			})
		}
		if err := g.Wait(); err != nil {
			return pluginManifest{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return pluginManifest{}, err
	}
	out := pluginManifest{Packages: map[string]string{}, Missing: []string{}}
	for i, id := range ids {
		if versions[i] == "" {
			out.Missing = append(out.Missing, id)
		} else {
			out.Packages[id] = versions[i]
		}
	}
	return out, nil
}

func runUniquePlugins(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	input := f.String("input_file", "plugins.jsonl", "workspace plugin inventory")
	output := f.String("output_file", "unique_identifiers.json", "package resolution JSON")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected manifest argument")
	}
	if err := pluginFilePaths(*input, *output); err != nil {
		return err
	}
	result, err := resolvePluginManifest(ctx, *input, migrationMarketplace(cfg))
	if err != nil {
		return err
	}
	if err = publishOperatorFile(ctx, *output, nil, func(w io.Writer) error { return json.NewEncoder(w).Encode(result) }); err != nil {
		return err
	}
	logger.InfoContext(ctx, "Plugin package manifest written", "resolved", len(result.Packages), "unresolved", len(result.Missing), "marketplace_enabled", cfg.Marketplace)
	return nil
}
