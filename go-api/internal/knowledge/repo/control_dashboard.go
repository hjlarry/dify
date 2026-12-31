package repo

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) RecordDashboard(ctx context.Context, r control.Dashboard, version int64, at time.Time) error {
	report, err := json.Marshal(r.Dependencies)
	if err != nil {
		return err
	}
	stamp := controlStamp(at)
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		l, err := q.LockControlLedger(ctx, r.Tenant)
		if err != nil {
			return err
		}
		if l.CasVersion != version {
			return errors.New("ledger version changed")
		}
		keys := make([]string, 0, len(r.Dependencies))
		for _, d := range r.Dependencies {
			if d.Active == 0 {
				continue
			}
			issue := d.Issue()
			if err = recordControlIssue(ctx, q, r.Tenant, l.ID.String(), issue); err != nil {
				return err
			}
			keys = append(keys, issue.Key)
		}
		if err = q.CloseAbsentLegacyIssues(ctx, sqlc.CloseAbsentLegacyIssuesParams{Tenant: r.Tenant, Ledger: l.ID.String(), Stamp: stamp, ActiveKeys: keys}); err != nil {
			return err
		}
		return expectTransition(q.ApplyLegacyDashboard(ctx, sqlc.ApplyLegacyDashboardParams{Tenant: r.Tenant, Version: version, Stamp: stamp, Report: report, Ready: r.Ready}))
	})
}
