package repo

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ClaimUpgradeReconciliation(ctx context.Context) (*domain.UpgradeReconciliation, error) {
	j := &domain.UpgradeReconciliation{Receipt: uuid.NewString()}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.ClaimUpgradeReconciliation(ctx, j.Receipt)
		if err != nil {
			return err
		}
		j.Job, j.Tenant, j.Owner, j.Control = row.Job, row.Tenant, row.Owner, row.Control
		j.Config = upgradeObject(row.ConfigSnapshot)
		rows, err := q.UnreconciledUpgradeDocuments(ctx, sqlc.UnreconciledUpgradeDocumentsParams{Tenant: j.Tenant, Job: j.Job})
		if err != nil {
			return err
		}
		j.Documents = make([]domain.UpgradeTarget, len(rows))
		for i, d := range rows {
			j.Documents[i] = domain.UpgradeTarget{ID: d.ID, Logical: d.Logical, Asset: d.Asset, Source: d.Source,
				ProviderItem: domain.UpgradeProviderItem(d.Kind, upgradeObject(d.DataSourceInfo)), Metadata: upgradeObject(d.MetadataSnapshot),
				Enabled: d.DesiredEnabled, Applied: d.Applied}
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return j, nil
}

func (s *Store) RecordUpgradeDocument(ctx context.Context, j *domain.UpgradeReconciliation, p domain.UpgradeProgress) error {
	if (p.Available || p.Finished || p.Failure == "") && uuid.Validate(p.Logical) != nil {
		return domain.ErrRetrieval
	}
	return upgradeChanged(sqlc.New(s.Pool).RecordUpgradeDocument(ctx, sqlc.RecordUpgradeDocumentParams{
		Tenant: j.Tenant, Job: j.Job, Receipt: j.Receipt, Item: p.Item, Logical: p.Logical, Available: p.Available, Finished: p.Finished, Failure: p.Failure}))
}

func (s *Store) ReleaseUpgradeReconciliation(ctx context.Context, j *domain.UpgradeReconciliation) error {
	return upgradeChanged(sqlc.New(s.Pool).ReleaseUpgradeReconciliation(ctx, sqlc.ReleaseUpgradeReconciliationParams{Tenant: j.Tenant, Job: j.Job, Receipt: j.Receipt}))
}
