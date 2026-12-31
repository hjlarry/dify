package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"log/slog"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/knowledge/repo"
	"github.com/langgenius/dify/go-api/internal/platform/config"
)

func outputEvidence(report any, err error) error {
	if err != nil {
		return err
	}
	return spaceOutput(report)
}

func runControlEvidence(ctx context.Context, cfg config.Config, _ *slog.Logger, command string, args []string, help io.Writer) error {
	f := flag.NewFlagSet(command, flag.ContinueOnError)
	f.SetOutput(help)
	input := f.String("input", "", "operator evidence JSONL file")
	var apply bool
	if spaceAction(command) != "final-delta" {
		f.BoolVar(&apply, "apply", false, "persist the verified evidence")
	}
	var ackFlag string
	var acknowledge bool
	switch spaceAction(command) {
	case "cleanup-start":
		ackFlag = "acknowledge-irreversible"
		f.BoolVar(&acknowledge, ackFlag, false, "confirm that reverting legacy permissions will no longer be possible")
	case "cleanup-complete":
		ackFlag = "acknowledge-executed"
		f.BoolVar(&acknowledge, ackFlag, false, "attest that the reviewed external migration has already been executed")
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if apply && ackFlag != "" && !acknowledge {
		return errors.New("--apply requires --" + ackFlag)
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	conn, err := maintenanceDB(ctx, cfg)
	if err != nil {
		return err
	}
	defer conn.Close()
	store := repo.Store{Pool: conn.PG}
	switch spaceAction(command) {
	case "final-delta":
		item, err := readControlInput[control.FinalDeltaInput](*input)
		if err != nil {
			return err
		}
		if err = store.RecordFinalDelta(ctx, item); err != nil {
			return err
		}
		return outputEvidence(store.ControlStatus(ctx, item.Tenant))
	case "shadow-report":
		items, err := readControlInputs[control.ShadowAuthorizationObservationInput](*input, false)
		if err != nil {
			return err
		}
		return outputEvidence(store.ReportShadow(ctx, items, apply))
	case "shadow-complete":
		item, err := readControlInput[control.ShadowCompletionInput](*input)
		if err != nil {
			return err
		}
		return outputEvidence(store.CompleteShadow(ctx, item, apply))
	case "cleanup-start":
		item, err := readControlInput[control.CleanupStartInput](*input)
		if err != nil {
			return err
		}
		return outputEvidence(store.StartCleanup(ctx, item, apply))
	case "cleanup-complete":
		item, err := readControlInput[control.CleanupCompletionEvidenceInput](*input)
		if err != nil {
			return err
		}
		return outputEvidence(store.CompleteCleanup(ctx, item, apply))
	case "cleanup-request":
		item, err := readControlInput[control.CleanupReadinessEvidenceInput](*input)
		if err != nil {
			return err
		}
		return outputEvidence(store.RequestCleanup(ctx, item, apply))
	case "cleanup-approve":
		item, err := readControlInput[control.CleanupApprovalInput](*input)
		if err != nil {
			return err
		}
		return outputEvidence(store.ApproveCleanup(ctx, item, apply))
	case "quarantine-resolve":
		items, err := readControlInputs[control.QuarantineResolutionInput](*input, false)
		if err != nil {
			return err
		}
		for _, item := range items {
			if err := outputEvidence(store.ResolveQuarantine(ctx, item, apply)); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("unknown control command")
	}
}
