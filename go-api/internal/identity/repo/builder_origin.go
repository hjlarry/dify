package repo

import (
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// BackfillBuilderOrigins is restricted to the legacy writer cutover. The
// account flow introduced later intentionally leaves some origins unset.
func (s *Store) BackfillBuilderOrigins(ctx context.Context) (int64, error) {
	q := sqlc.New(s.pool)
	ready, err := q.BuilderOriginReady(ctx)
	if err != nil {
		return 0, err
	}
	if !ready {
		return 0, errors.New("expected nullable accounts.first_workspace_created_at timestamp after the schema upgrade")
	}
	upper, err := q.BuilderOriginUpperID(ctx)
	if err != nil || upper == "" {
		return 0, err
	}
	var total int64
	args := sqlc.BackfillBuilderOriginsParams{UpperID: upper}
	for {
		batch, err := q.BackfillBuilderOrigins(ctx, args)
		if err != nil {
			return total, err
		}
		if batch.LastID == "" {
			return total, nil
		}
		total += batch.Updated
		args.AfterID = batch.LastID
	}
}
