package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/cmd/internal/backend"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/knowledge/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func runWorkspaceTransition(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	r := domain.CutoverRequest{Operation: domain.FreezeWorkspace}
	f.StringVar(&r.Tenant, "tenant-id", "", "workspace UUID")
	f.Int64Var(&r.Version, "expected-cas-version", -1, "current ledger version")
	at := f.String("at", "", "transition timestamp with explicit timezone")
	var cutoff string
	if spaceAction(command) == "cutover" {
		r.Operation = domain.ActivateWorkspace
		f.StringVar(&cutoff, "rollback-cutoff-at", "", "rollback deadline with explicit timezone")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || uuid.Validate(r.Tenant) != nil || r.Version < 0 {
		return errors.New("expected --tenant-id and --expected-cas-version")
	}
	var err error
	r.At, err = controlTime(*at)
	if err != nil {
		return err
	}
	if r.Operation == domain.ActivateWorkspace {
		r.Cutoff, err = controlTime(cutoff)
		if err != nil || !r.Cutoff.After(r.At) {
			return errors.New("expected --rollback-cutoff-at after cutover")
		}
	}
	b, err := backend.Open(ctx, cfg, nil)
	if err != nil {
		return err
	}
	defer b.Close()
	var remote usecase.WorkspaceActivation
	if b.Knowledge.SpaceGate != nil {
		remote = b.Knowledge.SpaceGate.Remote
	} else if b.Lifecycle != nil {
		remote, _ = b.Lifecycle.Remote.(usecase.WorkspaceActivation)
	}
	if remote == nil || b.Storage.PG == nil {
		return errors.New("workspace transition requires PostgreSQL and a KnowledgeFS lifecycle client")
	}
	store := repo.Store{Pool: b.Storage.PG}
	if err = usecase.AdvanceWorkspace(ctx, &store, remote, r); err != nil {
		return err
	}
	return outputEvidence(store.ControlStatus(ctx, r.Tenant))
}
