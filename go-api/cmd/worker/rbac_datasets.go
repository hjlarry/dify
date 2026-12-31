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
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runRBACDatasets(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	var o usecase.PermissionMigration
	f.StringVar(&o.Tenant, "tenant-id", "", "optional workspace UUID")
	f.StringVar(&o.Dataset, "dataset-id", "", "optional dataset UUID")
	f.IntVar(&o.Batch, "batch-size", 500, "datasets per database page")
	dry := f.Bool("dry-run", false, "preview proposed replacements (default)")
	f.BoolVar(&o.Apply, "apply", false, "apply legacy inclusion settings and partial member defaults")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || o.Tenant != "" && uuid.Validate(o.Tenant) != nil || o.Dataset != "" && uuid.Validate(o.Dataset) != nil || *dry && o.Apply {
		return errors.New("expected optional workspace and dataset UUIDs and either --dry-run or --apply")
	}
	var port commercial.EnterprisePort
	if o.Apply {
		if !cfg.RBACEnabled {
			return errors.New("applying dataset permissions requires RBAC_ENABLED=true")
		}
		_, p, err := httpclient.New(cfg)
		if err != nil {
			return err
		}
		port = p
		logger.Warn("whitelist replacement depends on the RBAC version. The pinned server retains existing members. Audit existing grants before relying on restricted access.")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	enc := json.NewEncoder(os.Stdout)
	o.Preview = func(d domain.LegacyDatasetAccess, automatic bool) error {
		return previewDatasetPermissions(enc, d, automatic)
	}
	result, err := usecase.MigrateDatasetPermissions(ctx, &repo.Store{Pool: conn.PG}, port, o)
	logger.Info("dataset permission migration", "dry_run", !o.Apply, "scanned", result.Scanned, "partial", result.Partial, "migrated", result.Migrated, "policies", result.Policies)
	return err
}

func previewDatasetPermissions(enc *json.Encoder, d domain.LegacyDatasetAccess, automatic bool) error {
	scope := "specific"
	if automatic {
		scope = "all"
	}
	type obj = map[string]any
	emit := func(action, member string, before, after, payload obj) error {
		args := obj{"tenant_id": d.Tenant, "account_id": d.Actor, "dataset_id": d.Dataset, "payload": payload}
		event := obj{"event": "dataset_permission_migration_proposed_change", "action": action, "dry_run": true, "tenant_id": d.Tenant, "dataset_id": d.Dataset, "operator_account_id": d.Actor,
			"before": before, "after": after, "call": obj{"method": "RBACService.DatasetAccess." + action, "kwargs": args}}
		if member != "" {
			event["target_account_id"] = member
			args["target_account_id"] = member
		}
		return enc.Encode(event)
	}
	if err := emit("replace_whitelist", "", obj{"legacy_dataset_permission": d.Permission, "legacy_partial_member_ids": d.Accounts}, obj{"rbac_whitelist_scope": scope}, obj{"automatic_include_workspace_members": automatic}); err != nil {
		return err
	}
	for _, member := range d.Accounts {
		policies := []string{"default"}
		if err := emit("replace_user_access_policies", member, obj{"legacy_dataset_permission": d.Permission, "legacy_partial_member_id": member}, obj{"rbac_user_access_policy_ids": policies}, obj{"access_policy_ids": policies}); err != nil {
			return err
		}
	}
	return nil
}
