package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func lockInventory(ctx context.Context, q *sqlc.Queries, in control.WorkspaceInventoryInput) (sqlc.LockControlInventoryRow, error) {
	row, err := q.LockControlInventory(ctx, in.Tenant)
	if err != nil {
		return row, missing(err, errors.New("workspace inventory not found"))
	}
	var initial control.Watermark
	if json.Unmarshal(row.SourceRevisionWatermark, &initial) != nil || initial != in.Source || row.SourceTaskWatermark != in.Tasks {
		return row, errors.New("workspace inventory watermarks conflict with the ledger")
	}
	return row, nil
}

func (s *Store) StartInventory(ctx context.Context, in control.WorkspaceInventoryInput) (bool, error) {
	revision, err := json.Marshal(in.Source)
	if err != nil {
		return false, err
	}
	var replay bool
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		n, err := q.StartControlInventory(ctx, sqlc.StartControlInventoryParams{Tenant: in.Tenant, Revision: revision, Tasks: in.Tasks})
		if err != nil || n == 1 {
			return err
		}
		if _, err = lockInventory(ctx, q, in); err != nil {
			return err
		}
		replay = true
		return nil
	})
	return replay, err
}

// A partial catch-up can be recorded while frozen. Activation separately
// requires the applied and final authorization and task watermarks to match.
func (s *Store) RecordFinalDelta(ctx context.Context, in control.FinalDeltaInput) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlInventory(ctx, in.Tenant)
		if err != nil {
			return err
		}
		if l.Phase != "frozen" || l.CasVersion != in.Version {
			return errors.New("expected the current frozen ledger version")
		}
		var initial control.Watermark
		if json.Unmarshal(l.SourceRevisionWatermark, &initial) != nil || !in.Final.Covers(initial) || in.FinalTasks < l.SourceTaskWatermark {
			return errors.New("final watermark precedes the inventory")
		}
		final, err := json.Marshal(in.Final)
		if err != nil {
			return err
		}
		applied, err := json.Marshal(in.Applied)
		if err != nil {
			return err
		}
		return expectTransition(q.RecordCutoverDelta(ctx, sqlc.RecordCutoverDeltaParams{Tenant: in.Tenant, Version: in.Version, FinalMark: final, AppliedMark: applied, FinalTasks: in.FinalTasks, AppliedTasks: in.AppliedTasks}))
	})
}
