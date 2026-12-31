package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

var knowledgeSpaceCommands = map[string]maintenanceFunc{
	"cleanup-complete":          runControlEvidence,
	"cleanup-start":             runControlEvidence,
	"cleanup-approve":           runControlEvidence,
	"cleanup-request":           runControlEvidence,
	"cleanup-status":            runCleanupStatus,
	"smoke":                     runControlObservation,
	"observe":                   runControlObservation,
	"rollback":                  runControlObservation,
	"freeze":                    runWorkspaceTransition,
	"cutover":                   runWorkspaceTransition,
	"final-delta":               runControlEvidence,
	"legacy-dashboard":          runControlDashboard,
	"shadow-complete":           runControlEvidence,
	"shadow-report":             runControlEvidence,
	"quarantine-resolve":        runControlEvidence,
	"shadow-start":              runControlReview,
	"shadow-approve":            runControlReview,
	"shadow-resolve":            runControlReview,
	"issue-approve":             runControlReview,
	"issue-resolve":             runControlReview,
	"backfill":                  runControlInventory,
	"inventory":                 runControlInventory,
	"greenfield-initialize":     runControlStatus,
	"status":                    runControlStatus,
	"legacy-check":              runControlStatus,
	"orphan-report":             runSpaceOrphans,
	"workspace-delete-request":  runSpaceCleanup,
	"workspace-delete-finalize": runSpaceCleanup,
	"dry-run":                   runSpaceRegistration,
	"register":                  runSpaceRegistration,
	"repair":                    runSpaceRegistration,
}

func runSpaceManagement(ctx context.Context, cfg config.Config, logger *slog.Logger, command string, args []string, help io.Writer) error {
	return runMaintenanceGroup(ctx, cfg, logger, command, args, help, knowledgeSpaceCommands)
}

func spaceAction(command string) string {
	return strings.TrimPrefix(command, "knowledge-fs-control-space ")
}
func spaceOutput(v any) error { return json.NewEncoder(os.Stdout).Encode(v) }

func runSpaceRegistration(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	action := spaceAction(command)
	var r control.Registration
	var id string
	var version int64
	f.StringVar(&r.Tenant, "tenant-id", "", "workspace UUID")
	if action != "dry-run" {
		f.StringVar(&r.Space, "knowledge-space-id", "", "remote KnowledgeFS space UUID")
		f.Int64Var(&r.Revision, "knowledge-space-revision", -1, "remote space revision")
		if action == "register" {
			f.StringVar(&r.Owner, "owner-account-id", "", "owner UUID")
			f.StringVar(&r.Key, "provisioning-key", "", "stable provisioning key")
		} else {
			f.StringVar(&id, "control-space-id", "", "control space UUID")
			f.Int64Var(&version, "expected-resource-version", -1, "current resource version")
		}
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if action != "dry-run" || r.Tenant != "" {
		if uuid.Validate(r.Tenant) != nil {
			return errors.New("expected --tenant-id UUID")
		}
	}
	if action != "dry-run" && (uuid.Validate(r.Space) != nil || r.Revision < 0) {
		return errors.New("expected a valid --knowledge-space-id and non-negative --knowledge-space-revision")
	}
	if action == "register" && (uuid.Validate(r.Owner) != nil || strings.TrimSpace(r.Key) == "") {
		return errors.New("expected --owner-account-id and --provisioning-key")
	}
	if action == "repair" && (uuid.Validate(id) != nil || version < 0) {
		return errors.New("expected --control-space-id and --expected-resource-version")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	switch action {
	case "dry-run":
		counts, err := store.ControlSpaceCounts(ctx, r.Tenant)
		if err != nil {
			return err
		}
		return spaceOutput(counts)
	case "register":
		created, replayed, err := store.RegisterControlSpace(ctx, r)
		if err != nil {
			return err
		}
		return spaceOutput(map[string]any{"control_space_id": created, "replayed": replayed})
	case "repair":
		if err := store.RepairControlSpace(ctx, r.Tenant, id, r.Space, r.Revision, version); err != nil {
			return err
		}
		return spaceOutput(map[string]any{"control_space_id": id, "state": "active"})
	}
	return fmt.Errorf("unknown management command %s", action)
}

func runSpaceCleanup(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	id := f.String("tenant-id", "", "workspace UUID")
	apply := f.Bool("apply", false, "persist cleanup changes")
	finalize := spaceAction(command) == "workspace-delete-finalize"
	var ack bool
	if finalize {
		f.BoolVar(&ack, "acknowledge-control-plane-purge", false, "confirm permanent local removal of terminal spaces")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	tenant, err := uuid.Parse(*id)
	if err != nil || f.NArg() != 0 {
		return errors.New("expected --tenant-id UUID")
	}
	if finalize && *apply && !ack {
		return errors.New("--apply requires --acknowledge-control-plane-purge")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	result := map[string]any{"apply": *apply, "tenant_id": tenant.String()}
	switch {
	case finalize:
		n, err := store.FinalizeWorkspaceCleanup(ctx, tenant.String(), *apply)
		if err != nil {
			return err
		}
		if *apply {
			result["purged_control_spaces"] = n
		} else {
			result["ready"] = true
		}
	case *apply:
		ids, commands, err := store.RequestWorkspaceCleanup(ctx, tenant.String())
		if err != nil {
			return err
		}
		result["control_space_ids"], result["operation_ids"] = ids, commands
	default:
		counts, err := store.ControlSpaceCounts(ctx, tenant.String())
		if err != nil {
			return err
		}
		result["by_state"], result["total"] = counts.States, counts.Total
	}
	return spaceOutput(result)
}

func runSpaceOrphans(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	limit := f.Int("limit", 500, "maximum number of local reconciliation candidates")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *limit < 1 || *limit > 10000 {
		return errors.New("expected --limit between 1 and 10000")
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	if b.Storage.PG == nil {
		return errors.New("orphan report requires PostgreSQL")
	}
	store := repo.Store{Pool: b.Storage.PG}
	rows, err := store.ManagementInventory(ctx, *limit)
	if err != nil {
		return err
	}
	var remote usecase.NamespaceLister
	if b.Lifecycle != nil {
		remote = b.Lifecycle.Remote
	} else if b.Knowledge.SpaceGate != nil {
		remote = b.Knowledge.SpaceGate.Remote
	}
	report, err := usecase.SpaceOrphans(ctx, rows, remote)
	if err != nil {
		return err
	}
	return spaceOutput(report)
}

func runControlStatus(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	tenant := f.String("tenant-id", "", "workspace UUID")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || uuid.Validate(*tenant) != nil {
		return errors.New("expected --tenant-id UUID")
	}
	if spaceAction(command) == "greenfield-initialize" {
		b, err := backend.Open(ctx, cfg, nil)
		if err != nil {
			return err
		}
		defer b.Close()
		if b.Storage.PG == nil || b.Knowledge.SpaceGate == nil {
			return errors.New("workspace initialization requires PostgreSQL and KnowledgeFS")
		}
		if err = b.Knowledge.SpaceGate.Require(ctx, *tenant); err != nil {
			return err
		}
		store := repo.Store{Pool: b.Storage.PG}
		status, err := store.GreenfieldStatus(ctx, *tenant)
		if err != nil {
			return err
		}
		return spaceOutput(status)
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	status, err := store.ControlStatus(ctx, *tenant)
	if err != nil {
		return err
	}
	if spaceAction(command) == "legacy-check" {
		passed := status.LegacyReady()
		if err := spaceOutput(map[string]any{"tenant_id": *tenant, "passed": passed, "status": status}); err != nil {
			return err
		}
		if !passed {
			return errMaintenanceReported
		}
		return nil
	}
	return spaceOutput(status)
}
