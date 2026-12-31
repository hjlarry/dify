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
