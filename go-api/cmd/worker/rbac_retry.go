package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"slices"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runRetryAccess(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	tenant := f.String("tenant-id", "", "workspace UUID")
	resource := f.String("resource-type", "all", "app, dataset, agent or all")
	dry := f.Bool("dry-run", false, "list resources without queueing access checks")
	if err := f.Parse(args); err != nil {
		return err
	}
	id, err := uuid.Parse(*tenant)
	kinds := []string{"app", "dataset", "agent"}
	if err != nil || f.NArg() != 0 || (*resource != "all" && !slices.Contains(kinds, *resource)) {
		return errors.New("expected a workspace UUID and supported resource type")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.New(conn.PG, cfg.StoragePath)
	owner, err := store.MigrationOwner(ctx, id.String())
	if errors.Is(err, domain.ErrMemberMissing) {
		return fmt.Errorf("workspace owner not found for %s", id)
	}
	if err != nil {
		return err
	}
	queue := usecase.Console{Sessions: repo.NewSessions(conn.Redis, cfg.RedisPrefix)}
	if !*dry && !cfg.RBACEnabled {
		logger.Warn("queue requires a worker with RBAC_ENABLED=true")
	}
	total := 0
	for _, kind := range kinds {
		if *resource != "all" && kind != *resource {
			continue
		}
		cursor := domain.AccessSync{Tenant: owner.Tenant, Actor: owner.Actor, Member: owner.Actor, Join: owner.ActorJoin, Kind: kind}
		n := 0
		for {
			resources, err := store.AccessSyncPage(ctx, cursor, 500)
			if err != nil {
				return err
			}
			for _, r := range resources {
				if !*dry {
					target := commercial.AccessTarget{Tenant: owner.Tenant, Actor: owner.Actor, Kind: kind, Resource: r}
					if err = queue.IncludeWorkspaceMembers(ctx, target); err != nil {
						return fmt.Errorf("queue %s %s after %d tasks: %w", kind, r, total, err)
					}
				}
				logger.Info("workspace resource", "kind", kind, "id", r, "dry_run", *dry)
				n++
				total++
			}
			if len(resources) < 500 {
				break
			}
			cursor.After = resources[len(resources)-1]
		}
		logger.Info("resource access scan", "kind", kind, "resources", n)
	}
	logger.Info("resource access retry", "total", total, "dry_run", *dry)
	return nil
}
