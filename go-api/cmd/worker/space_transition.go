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
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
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

func runControlObservation(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	tenant := f.String("tenant-id", "", "workspace UUID")
	version := f.Int64("expected-cas-version", -1, "current ledger version")
	action := spaceAction(command)
	var input, at, start, end, expiry, observed string
	switch action {
	case "smoke":
		f.StringVar(&input, "input", "", "production smoke evidence JSONL file")
	case "rollback":
		f.StringVar(&at, "at", "", "rollback timestamp with explicit timezone")
	case "observe":
		f.StringVar(&start, "started-at", "", "start of observation")
		f.StringVar(&end, "window-ends-at", "", "end of observation window")
		f.StringVar(&expiry, "maximum-task-expires-at", "", "latest legacy task expiry")
		f.StringVar(&observed, "observed-at", "", "timestamp of completed observation")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || uuid.Validate(*tenant) != nil || *version < 0 {
		return errors.New("expected --tenant-id and --expected-cas-version")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	switch action {
	case "smoke":
		results, e := readControlInput[control.CutoverSmokeResultsInput](input)
		if e != nil {
			return e
		}
		err = store.RecordSmoke(ctx, *tenant, *version, results)
	case "rollback":
		stamp, e := controlTime(at)
		if e != nil {
			return e
		}
		err = store.RollbackCutover(ctx, *tenant, *version, stamp)
	case "observe":
		if observed != "" {
			if start != "" || end != "" || expiry != "" {
				return errors.New("--observed-at cannot be combined with observation start options")
			}
			stamp, e := controlTime(observed)
			if e != nil {
				return e
			}
			err = store.CompleteObservation(ctx, *tenant, *version, stamp)
		} else {
			a, e1 := controlTime(start)
			b, e2 := controlTime(end)
			c, e3 := controlTime(expiry)
			if e1 != nil || e2 != nil || e3 != nil {
				return errors.New("expected offset timestamps for --started-at, --window-ends-at and --maximum-task-expires-at")
			}
			err = store.StartObservation(ctx, *tenant, *version, a, b, c)
		}
	}
	if err != nil {
		return err
	}
	return outputEvidence(store.ControlStatus(ctx, *tenant))
}
