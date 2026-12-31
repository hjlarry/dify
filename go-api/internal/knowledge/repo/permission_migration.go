package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) LegacyDatasetPermissions(ctx context.Context, tenant, dataset, after string, limit int32) ([]domain.LegacyDatasetAccess, error) {
	rows, err := sqlc.New(s.Pool).RBACMigrationDatasets(ctx, sqlc.RBACMigrationDatasetsParams{Tenant: tenant, Dataset: dataset, AfterID: after, PageSize: limit})
	if err != nil {
		return nil, err
	}
	out := make([]domain.LegacyDatasetAccess, len(rows))
	for i, r := range rows {
		out[i] = domain.LegacyDatasetAccess{Tenant: r.Tenant, Dataset: r.Dataset, Actor: r.Actor, Permission: r.Permission, Accounts: r.Accounts}
	}
	return out, nil
}
