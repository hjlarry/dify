package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"os"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/commercial/httpclient"
	"github.com/langgenius/dify/go-api/internal/identity/repo"
	"github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runRBACScopes(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	var o usecase.ScopeMigration
	f.StringVar(&o.Tenant, "tenant-id", "", "optional workspace UUID")
	f.StringVar(&o.Kind, "resource-type", "all", "app, dataset or all")
	f.StringVar(&o.Resource, "resource-id", "", "optional resource UUID for one resource type")
	f.IntVar(&o.Batch, "batch-size", 500, "resources per page")
	f.IntVar(&o.MemberBatch, "member-batch-size", 500, "members per policy batch")
	dry := f.Bool("dry-run", false, "preview changes without writing (default)")
	f.BoolVar(&o.Apply, "apply", false, "enable automatic inclusion on only_me resources and write member policies")
	f.BoolVar(&o.ResumeMembers, "resume-members", false, "repair a single interrupted policy sync after enabling automatic inclusion")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || o.Tenant != "" && uuid.Validate(o.Tenant) != nil || o.Resource != "" && uuid.Validate(o.Resource) != nil || *dry && o.Apply {
		return errors.New("expected optional workspace and resource UUIDs and either --dry-run or --apply")
	}
	if !cfg.RBACEnabled {
		return errors.New("scope migration requires RBAC_ENABLED=true")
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
	enc := json.NewEncoder(os.Stdout)
	o.Report = func(t commercial.AccessTarget, v commercial.ResourceWhitelist) error {
		event := "only_me_resource_whitelist_scope_migration_proposed_change"
		if o.ResumeMembers {
			event = "resource_whitelist_policy_recovery"
		}
		return enc.Encode(map[string]any{
			"event": event, "dry_run": !o.Apply, "tenant_id": t.Tenant, "operator_account_id": t.Actor, "resource_type": t.Kind, "resource_id": t.Resource,
			"before": map[string]any{"rbac_whitelist_scope": v.LegacyScope, "legacy_account_ids": v.Accounts},
			"after":  map[string]any{"automatic_include_workspace_members": true, "default_policy_member_source": "workspace_members"},
		})
	}
	console := usecase.Console{Config: cfg, Enterprise: port}
	out, err := console.MigrateWhitelistScopes(ctx, repo.New(conn.PG, cfg.StoragePath), o)
	logger.Info("resource whitelist migration", "dry_run", !o.Apply, "scanned", out.Scanned, "matched", out.Matched, "migrated", out.Changed, "member_batches", out.MemberBatches)
	return err
}
