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

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

var knowledgeSpaceCommands = map[string]maintenanceFunc{
	"dry-run":  runSpaceRegistration,
	"register": runSpaceRegistration,
	"repair":   runSpaceRegistration,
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
