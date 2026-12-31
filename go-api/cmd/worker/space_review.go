package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func controlTime(raw string) (time.Time, error) {
	t, err := time.Parse(time.RFC3339Nano, strings.Replace(raw, " ", "T", 1))
	if err != nil || t.IsZero() {
		return time.Time{}, errors.New("expected a timestamp with an explicit timezone")
	}
	return t.UTC().Truncate(time.Microsecond), nil
}

func runControlReview(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	action := spaceAction(command)
	start := action == "shadow-start"
	in := control.Review{Shadow: strings.HasPrefix(action, "shadow-"), Approve: strings.HasSuffix(action, "-approve")}
	f.StringVar(&in.Tenant, "tenant-id", "", "workspace UUID")
	at := f.String("at", "", "timestamp with explicit timezone")
	var version int64
	if start {
		f.Int64Var(&version, "expected-cas-version", -1, "current ledger version")
	} else {
		key := "issue-key"
		if in.Shadow {
			key = "diff-key"
		}
		f.StringVar(&in.Key, key, "", "record key from status")
		f.StringVar(&in.Actor, "account-id", "", "reviewer account UUID")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || uuid.Validate(in.Tenant) != nil {
		return errors.New("expected a --tenant-id UUID")
	}
	if start && version < 0 {
		return errors.New("expected a nonnegative --expected-cas-version")
	}
	if !start && (in.Key == "" || uuid.Validate(in.Actor) != nil) {
		return errors.New("expected a record key and --account-id UUID")
	}
	if start && *at == "" {
		in.At = time.Now().UTC()
	} else {
		t, err := controlTime(*at)
		if err != nil {
			return err
		}
		in.At = t
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	if start {
		err = store.StartShadow(ctx, in.Tenant, version, in.At)
	} else {
		err = store.ReviewControl(ctx, in)
	}
	if err != nil {
		return err
	}
	status, err := store.ControlStatus(ctx, in.Tenant)
	if err != nil {
		return err
	}
	return spaceOutput(status)
}

func runControlDashboard(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	tenant := f.String("tenant-id", "", "workspace UUID")
	file := f.String("input", "", "dependency JSONL file, empty for no dependencies")
	stamp := f.String("checked-at", "", "timestamp with explicit timezone")
	version := f.Int64("expected-cas-version", -1, "current ledger version, required with --apply")
	apply := f.Bool("apply", false, "persist dependency evidence")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || uuid.Validate(*tenant) != nil {
		return errors.New("expected a --tenant-id UUID")
	}
	if *apply && *version < 0 {
		return errors.New("expected a nonnegative --expected-cas-version")
	}
	checked, err := controlTime(*stamp)
	if err != nil {
		return err
	}
	items, err := readControlInputs[control.LegacyDependencyInput](*file, true)
	if err != nil {
		return err
	}
	report, err := control.DependencyDashboard(*tenant, items, *apply)
	if err != nil {
		return err
	}
	if *apply {
		conn, err := maintenanceDB(ctx, cfg)
		if err != nil {
			return err
		}
		defer conn.Close()
		store := repo.Store{Pool: conn.PG}
		if err = store.RecordDashboard(ctx, report, *version, checked); err != nil {
			return err
		}
	}
	return spaceOutput(report)
}
