package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

var dataMigrationCommands = map[string]maintenanceFunc{
	"legacy-model-types":                     runLegacyModelTypes,
	"rbac-migrate-resource-whitelist-scopes": runRBACScopes,
	"rbac-migrate-dataset-permissions":       runRBACDatasets,
}

func runDataMigrate(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	return runMaintenanceGroup(ctx, cfg, logger, command, args, help, dataMigrationCommands)
}

func runMaintenanceGroup(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer, commands map[string]maintenanceFunc) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		if _, err := fmt.Fprintln(help, "Commands"); err != nil {
			return err
		}
		for _, key := range slices.Sorted(maps.Keys(commands)) {
			if _, err := fmt.Fprintln(help, " ", key); err != nil {
				return err
			}
		}
		return flag.ErrHelp
	}
	run := commands[args[0]]
	if run == nil {
		return fmt.Errorf("unknown %s command", command)
	}
	return run(ctx, cfg, logger, command+" "+args[0], args[1:], help)
}

func modelOptions(dst *[]string) func(string) error {
	return func(value string) error {
		for item := range strings.SplitSeq(value, ",") {
			item = strings.TrimSpace(item)
			if item != "" && !slices.Contains(*dst, item) {
				*dst = append(*dst, item)
			}
		}
		return nil
	}
}

func migrationTenants(ctx context.Context, path string) ([]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	tenants := []string{}
	seen := map[string]bool{}
	input := bufio.NewScanner(file)
	for input.Scan() {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		line := strings.TrimSpace(input.Text())
		if line == "" {
			continue
		}
		id, err := uuid.Parse(line)
		if err != nil {
			return nil, errors.New("invalid workspace UUID in tenant file")
		}
		if !seen[id.String()] {
			tenants = append(tenants, id.String())
			seen[id.String()] = true
		}
	}
	return tenants, input.Err()
}

func runLegacyModelTypes(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	var job usecase.ModelTypeMigration
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	f.BoolVar(&job.Apply, "apply", false, "apply changes, default is dry run")
	f.IntVar(&job.Concurrency, "concurrency", runtime.NumCPU(), "parallel workspace workers")
	f.Func("tables", "comma-separated model tables, repeatable", modelOptions(&job.Tables))
	f.Func("model-types", "llm, text-embedding or rerank, repeatable", modelOptions(&job.Types))
	tenants := f.String("tenant-id-file", "", "optional workspace UUIDs, one per line")
	output := f.String("output", "", "private JSON lines event log, defaults to stdout")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || job.Concurrency < 1 {
		return errors.New("expected a positive concurrency")
	}
	if err := job.Validate(); err != nil {
		return err
	}
	if *tenants != "" {
		var err error
		job.Tenants, err = migrationTenants(ctx, *tenants)
		if err != nil {
			return err
		}
		if *output != "" {
			if err = pluginFilePaths(*tenants, *output); err != nil {
				return errors.New("use distinct workspace list and audit paths")
			}
		}
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	job.Store = &repo.Store{Pool: conn.PG, Cache: conn.Redis, Prefix: cfg.RedisPrefix}
	if *output == "" {
		return job.Run(ctx, os.Stdout)
	}
	if info, err := os.Lstat(*output); err == nil && !info.Mode().IsRegular() {
		return errors.New("model audit path must be a regular file")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Publish a private audit stream before the first transaction, so
	// earlier committed groups remain visible if a later group fails.
	audit, err := os.CreateTemp(filepath.Dir(*output), ".dify-model-audit-*")
	if err != nil {
		return err
	}
	if err = os.Rename(audit.Name(), *output); err != nil {
		return errors.Join(err, audit.Close(), os.Remove(audit.Name()))
	}
	return errors.Join(job.Run(ctx, audit), audit.Sync(), audit.Close())
}
