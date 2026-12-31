package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runRBACMembers(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	var o usecase.MemberRoleMigration
	f.StringVar(&o.Tenant, "tenant-id", "", "optional workspace UUID")
	f.BoolVar(&o.DryRun, "dry-run", false, "show builtin role mappings without changing bindings")
	f.IntVar(&o.DBBatch, "db-batch-size", 5000, "members per database page")
	f.IntVar(&o.APIBatch, "api-batch-size", 200, "members per remote lookup")
	f.IntVar(&o.Workers, "workers", 1, "concurrent role replacements per batch")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || o.Tenant != "" && uuid.Validate(o.Tenant) != nil {
		return errors.New("expected an optional workspace UUID")
	}
	if !cfg.RBACEnabled {
		return errors.New("role migration requires RBAC_ENABLED=true")
	}
	_, port, err := httpclient.New(cfg)
	if err != nil {
		return err
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	console := usecase.Console{Config: cfg, Enterprise: port}
	o.Preview = func(m domain.MemberTarget, role string) {
		logger.Info("member role replacement", "tenant", m.Tenant, "member", m.Member, "legacy_role", m.Role, "rbac_role_id", role)
	}
	out, err := console.MigrateMemberRoles(ctx, repo.New(conn.PG, cfg.StoragePath), o)
	logger.Info("member role migration", "tenants", out.Tenants, "scanned", out.Scanned, "migrated", out.Migrated, "skipped", out.Skipped, "dry_run", o.DryRun)
	return err
}
