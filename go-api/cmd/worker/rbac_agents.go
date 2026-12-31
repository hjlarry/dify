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

func runRBACAgents(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	var o usecase.AgentMigration
	f.StringVar(&o.Tenant, "tenant-id", "", "optional workspace UUID")
	f.IntVar(&o.Batch, "batch-size", 500, "workspaces per page")
	f.IntVar(&o.AgentBatch, "agent-batch-size", 500, "agents per access state lookup")
	f.IntVar(&o.MemberBatch, "member-batch-size", 500, "workspace members per policy batch")
	f.BoolVar(&o.Apply, "apply", false, "update agent roles, templates and uninitialized agent access")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || o.Tenant != "" && uuid.Validate(o.Tenant) != nil {
		return errors.New("expected an optional workspace UUID")
	}
	if !cfg.RBACEnabled {
		return errors.New("agent migration requires RBAC_ENABLED=true")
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
	events := agentMigrationLog{out: json.NewEncoder(os.Stdout), apply: o.Apply}
	o.ReportAgent = events.agent
	o.ReportRole = events.role
	console := usecase.Console{Config: cfg, Enterprise: port}
	out, err := console.MigrateAgentPermissions(ctx, repo.New(conn.PG, cfg.StoragePath), o)
	logger.Info("agent permission migration", "dry_run", !o.Apply, "tenants", out.Tenants, "roles", out.Roles, "skipped_roles", out.SkippedRoles, "templates", out.Templates, "agents", out.Changed, "initialized", out.Initialized, "missing_scope", out.MissingScope)
	return err
}

type agentMigrationLog struct {
	out   *json.Encoder
	apply bool
}

func (l agentMigrationLog) outcome(stem string) string {
	if l.apply {
		return stem + "_applied"
	}
	return stem + "_proposed_change"
}

func (l agentMigrationLog) role(tenant string, r commercial.AgentRoleMigration) error {
	e := map[string]any{"dry_run": !l.apply, "role_id": r.ID, "role_name": r.Name}
	stem := "agent_manage_role_template_migration"
	if tenant != "" {
		stem = "agent_manage_role_migration"
		e["tenant_id"] = tenant
	}
	if r.Skipped != "" {
		e["event"], e["reason"] = stem+"_skipped", r.Skipped
	} else {
		e["event"] = l.outcome(stem)
		e["after"] = map[string]any{"added_keys": r.Added, "removed_keys": r.Removed, "bound_policies": r.Policies}
	}
	return l.out.Encode(e)
}

func (l agentMigrationLog) agent(v usecase.AgentAccessEvent) error {
	e := map[string]any{"agent_id": v.Agent.ID, "tenant_id": v.Target.Tenant}
	if v.Failure != nil {
		e["event"], e["error"] = "agent_access_bootstrap_failed", v.Failure.Error()
		return l.out.Encode(e)
	}
	e["dry_run"] = !l.apply
	if v.Target.Kind == "app" {
		e["event"] = "agent_backing_app_has_specific_whitelist"
		e["app_id"], e["backing_app_account_ids"] = v.Agent.BackingApp, v.Previous.Accounts
		return l.out.Encode(e)
	}
	e["operator_account_id"] = v.Target.Actor
	if v.Skip != "" {
		e["event"], e["reason"] = "agent_access_bootstrap_skipped", v.Skip
	} else {
		e["event"] = l.outcome("agent_access_bootstrap")
		e["before"] = map[string]any{"rbac_whitelist_scope": v.Previous.LegacyScope, "whitelist_account_ids": v.Previous.Accounts}
		e["after"] = map[string]any{"automatic_include_workspace_members": true, "default_policy_member_source": "workspace_members", "creator_access_policy_synced": v.Agent.Creator != ""}
		if v.Agent.Creator == "" {
			e["reason"] = "no_creator"
		}
	}
	return l.out.Encode(e)
}
