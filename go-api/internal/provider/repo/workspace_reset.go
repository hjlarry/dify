package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

type WorkspaceReset struct {
	Workspaces int
	Recovered  bool
}

// ResetWorkspaceKeys is an installation-wide maintenance operation. Writers
// must remain stopped across the database commit and key publication.
func (v Vault) ResetWorkspaceKeys(ctx context.Context, dry bool) (WorkspaceReset, error) {
	var report WorkspaceReset
	if dry {
		rows, err := sqlc.New(v.Pool).WorkspaceKeyResetTargets(ctx)
		report.Workspaces = len(rows)
		return report, err
	}
	err := pgx.BeginFunc(ctx, v.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockWorkspaceKeyReset(ctx); err != nil {
			return err
		}
		rows, err := q.WorkspaceKeyResetTargets(ctx)
		if err != nil {
			return err
		}
		report.Workspaces = len(rows)
		for _, row := range rows {
			finished, err := v.Keys.FinishWorkspaceKey(ctx, row.ID, row.PublicKey)
			if err != nil {
				return err
			}
			report.Recovered = report.Recovered || finished
		}
		if report.Recovered || len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			public, err := v.Keys.StageWorkspaceKey(ctx, row.ID)
			if err != nil {
				return err
			}
			n, err := q.ResetWorkspaceKey(ctx, sqlc.ResetWorkspaceKeyParams{Tenant: row.ID, PublicKey: public})
			if err != nil {
				return err
			}
			if n != 1 {
				return errors.New("workspace changed during key reset")
			}
		}
		return q.ResetWorkspaceProviders(ctx)
	})
	if err != nil || report.Recovered || report.Workspaces == 0 || v.Keys.Vault != nil {
		return report, err
	}
	// A second process may finish recovery before we reacquire the lock.
	// Verify the durable copy if the pending object is already gone.
	_, err = v.RecoverWorkspaceKeys(ctx)
	return report, err
}

// RecoverWorkspaceKeys finishes committed local replacements without
// starting a new reset, even if a prior success response was lost.
func (v Vault) RecoverWorkspaceKeys(ctx context.Context) (int, error) {
	if v.Keys.Vault != nil {
		return 0, errors.New("no local workspace keys to recover")
	}
	count := 0
	err := pgx.BeginFunc(ctx, v.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockWorkspaceKeyReset(ctx); err != nil {
			return err
		}
		rows, err := q.WorkspaceKeyResetTargets(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			finished, err := v.Keys.FinishWorkspaceKey(ctx, row.ID, row.PublicKey)
			if err != nil {
				return err
			}
			if finished {
				count++
			} else {
				keys := v.Keys
				keys.Cache = nil
				if _, err := keys.Load(ctx, row.ID, false, row.PublicKey); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return count, err
}
