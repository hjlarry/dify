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
	return readUpgrade(ctx, sqlc.New(s.Pool), a, id)
}

func readUpgrade(ctx context.Context, q *sqlc.Queries, a domain.Scope, id string) (*domain.UpgradeJob, error) {
	rows, err := q.UpgradeProgress(ctx, sqlc.UpgradeProgressParams{Tenant: a.Tenant, Datasets: []string{a.Dataset}, Job: id})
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

func (s *Store) UpgradePreferences(ctx context.Context, a domain.Scope) (domain.UpgradePreferences, error) {
	var p domain.UpgradePreferences
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		d, err := dataset(ctx, q, a)
		if err != nil {
			return err
		}
		latest, err := latestUpgrades(ctx, q, a.Tenant, []string{a.Dataset})
		if err != nil {
			return err
		}
		p.Latest, p.Provider = latest[a.Dataset], d.Provider
		rerank, _ := jsonObject(d.RetrievalModel)["reranking_model"].(object)
		p.Legacy = map[string]domain.UpgradeModel{
			"text-embedding": {Provider: value(d.EmbeddingModelProvider), Model: value(d.EmbeddingModel)},
			"rerank":         {Provider: domain.Text(rerank["reranking_provider_name"]), Model: domain.Text(rerank["reranking_model_name"])},
		}
		p.Defaults, err = upgradeDefaults(ctx, q, a.Tenant)
		return err
	})
	return p, err
}

func (s *Store) RetryUpgrade(ctx context.Context, a domain.Scope, id string) error {
	if uuid.Validate(id) != nil {
		return domain.ErrUpgradeMissing
	}
	return s.change(ctx, a, true, func(q *sqlc.Queries) error {
		row, err := q.LockRetryUpgrade(ctx, sqlc.LockRetryUpgradeParams{Tenant: a.Tenant, Dataset: a.Dataset, Job: id})
		if err != nil {
			return missing(err, domain.ErrUpgradeMissing)
		}
		switch {
		case row.Status == "succeeded":
			return domain.UpgradeConflict("Successful upgrades cannot be retried")
		case row.Active:
			return nil
		case row.Busy:
			return domain.UpgradeConflict("Another Dataset upgrade is already in progress")
		}
		if err = q.RequeueUpgrade(ctx, id); err != nil {
			return err
		}
		return q.RenewUpgradeFiles(ctx, id)
	})
}

func upgradeDefaults(ctx context.Context, q *sqlc.Queries, tenant string) (map[string]domain.UpgradeModel, error) {
	defaults, err := q.WorkspaceDefaultModels(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := map[string]domain.UpgradeModel{}
	for _, v := range defaults {
		model := domain.UpgradeModel{Provider: v.ProviderName, Model: v.ModelName}
		if model.Present() {
			out[v.ModelType] = model
		}
	}
	return out, nil
}
