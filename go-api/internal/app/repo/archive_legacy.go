package repo

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain/archive"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func legacyHistory(ctx context.Context, q *sqlc.Queries, id string) (archive.LegacyRun, error) {
	var r archive.LegacyRun
	logs, err := q.LegacyArchiveLogs(ctx, id)
	if err != nil {
		return r, err
	}
	if len(logs) == 0 {
		return r, archive.ErrScope
	}
	first := logs[0]
	r = archive.LegacyRun{ID: id, Tenant: first.Tenant, App: first.App, Flow: first.Flow, Created: first.RunCreatedAt.Time}
	if !r.Valid() {
		return r, archive.ErrScope
	}
	for _, l := range logs {
		if l.Tenant != r.Tenant || l.App != r.App || l.Flow != r.Flow || !l.RunCreatedAt.Time.Equal(r.Created) {
			return archive.LegacyRun{}, archive.ErrDrift
		}
		r.Logs = append(r.Logs, l.ID)
	}
	return r, nil
}

func (s *Store) LegacyHistory(ctx context.Context, id string) (archive.LegacyRun, error) {
	return legacyHistory(ctx, sqlc.New(s.Pool), id)
}

// The V1 writer created a log per app log. Lock all of them again
// after reading the ZIP. A successful restore consumes them atomically.
func (s *Store) ChangeLegacyHistory(ctx context.Context, r archive.LegacyRun, data archive.Snapshot, restore, dry bool, renew func() bool) (int64, error) {
	if err := r.Check(data); err != nil {
		return 0, err
	}
	ids := []string{r.ID}
	var count int64
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		locked, err := legacyHistory(ctx, q, r.ID)
		if err != nil {
			return err
		}
		if !slices.Equal(locked.Logs, r.Logs) || locked.Check(data) != nil {
			return archive.ErrDrift
		}
		if err = guardHistory(ctx, q, r.Tenant, ids, data); err != nil {
			return err
		}
		live, err := historyRows(ctx, q, ids, data)
		if err != nil {
			return err
		}
		changes := live
		if restore {
			changes, err = data.Missing(live)
		} else {
			err = data.CheckLive(live, true)
		}
		if err != nil {
			return err
		}
		for _, rows := range changes {
			count += int64(len(rows))
		}
		if dry {
			return nil
		}
		if !renew() {
			return archive.ErrTransition
		}
		if restore {
			err = restoreHistory(ctx, q, changes)
		} else {
			err = deleteHistory(ctx, q, r.Tenant, ids, live)
		}
		if err != nil {
			return err
		}
		after, err := historyRows(ctx, q, ids, data)
		if err != nil {
			return err
		}
		if restore {
			if err = data.CheckLive(after, true); err != nil {
				return err
			}
			n, err := q.ConsumeLegacyArchiveLogs(ctx, sqlc.ConsumeLegacyArchiveLogsParams{Tenant: r.Tenant, Run: r.ID, App: r.App, Flow: r.Flow, Ids: r.Logs})
			if err != nil {
				return err
			}
			if n != int64(len(r.Logs)) {
				return archive.ErrDrift
			}
		} else if !after.Empty() {
			return archive.ErrDrift
		}
		if !renew() {
			return archive.ErrTransition
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
