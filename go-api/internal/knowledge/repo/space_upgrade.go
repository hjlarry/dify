package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func upgradeTime(t time.Time) string {
	if t.Nanosecond() == 0 {
		return t.Format("2006-01-02T15:04:05")
	}
	return t.Format("2006-01-02T15:04:05.000000")
}
func upgradeStatus(r sqlc.UpgradeProgressRow) domain.UpgradeJob {
	j := domain.UpgradeJob{ID: r.ID, Dataset: r.Dataset, Status: r.Status, Stage: r.Stage, SnapshotAt: upgradeTime(r.SnapshotAt.Time),
		TotalDocuments: r.TotalDocuments, CompletedDocuments: r.CompletedDocuments, TotalSources: r.TotalSources, CompletedSources: r.CompletedSources,
		LastErrorCode: r.LastErrorCode, LastErrorMessage: r.LastErrorMessage}
	if r.Control != "" {
		j.Control = &r.Control
	}
	if r.CompletedAt.Valid {
		at := upgradeTime(r.CompletedAt.Time)
		j.CompletedAt = &at
	}
	return j
}

func latestUpgrades(ctx context.Context, q *sqlc.Queries, tenant string, datasets []string) (map[string]*domain.UpgradeJob, error) {
	rows, err := q.UpgradeProgress(ctx, sqlc.UpgradeProgressParams{Tenant: tenant, Datasets: datasets})
	if err != nil {
		return nil, err
	}
	out := make(map[string]*domain.UpgradeJob, len(rows))
	for _, r := range rows {
		j := upgradeStatus(r)
		out[r.Dataset] = &j
	}
	return out, nil
}

func (s *Store) UpgradeJob(ctx context.Context, a domain.Scope, id string) (*domain.UpgradeJob, error) {
	if uuid.Validate(id) != nil {
		return nil, domain.ErrUpgradeMissing
	}
	rows, err := sqlc.New(s.Pool).UpgradeProgress(ctx, sqlc.UpgradeProgressParams{Tenant: a.Tenant, Datasets: []string{a.Dataset}, Job: id})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, domain.ErrUpgradeMissing
	}
	j := upgradeStatus(rows[0])
	return &j, nil
}

// Reuse the dataset list's permission and RBAC predicates in the same
// snapshot as the jobs. A deleted or inaccessible dataset contributes none.
func (s *Store) RecoverableUpgrades(ctx context.Context, a domain.Scope) ([]domain.UpgradeJob, error) {
	out := []domain.UpgradeJob{}
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		jobs, err := q.UpgradeProgress(ctx, sqlc.UpgradeProgressParams{Tenant: a.Tenant, Recoverable: true})
		if err != nil || len(jobs) == 0 {
			return err
		}
		ids := make([]string, 0, len(jobs))
		visible := map[string]bool{}
		for _, j := range jobs {
			if _, found := visible[j.Dataset]; !found {
				ids = append(ids, j.Dataset)
				visible[j.Dataset] = false
			}
		}
		page, err := datasetPage(ctx, q, a, domain.DatasetFilter{FilterPage: domain.FilterPage{Page: 1, Limit: len(ids)}, IDs: ids})
		if err != nil {
			return err
		}
		for _, id := range page.Results {
			// An operator may still have an explicit grant on a dataset
			// that has since become private. Apply the detail check as well.
			a.Dataset = id
			if err := access(ctx, q, a); err != nil {
				if errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrMissing) {
					continue
				}
				return err
			}
			visible[id] = true
		}
		for _, r := range jobs {
			if visible[r.Dataset] {
				out = append(out, upgradeStatus(r))
			}
		}
		return nil
	})
	return out, err
}
