package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) LegacyMetadataPage(ctx context.Context, after string) ([]domain.Scope, error) {
	rows, err := sqlc.New(s.Pool).LegacyMetadataDatasets(ctx, after)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Scope, len(rows))
	for i, r := range rows {
		out[i] = domain.Scope{Tenant: r.Tenant, Dataset: r.Dataset}
	}
	return out, nil
}

// The schema has no unique constraint for field names or bindings. Serialize
// against normal metadata mutations on the dataset row and add both together.
func (s *Store) RestoreLegacyMetadata(ctx context.Context, a domain.Scope, builtins []string) (fields, bindings int64, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, e := q.LockKnowledgeDataset(ctx, sqlc.LockKnowledgeDatasetParams{Tenant: a.Tenant, Dataset: a.Dataset})
		if errors.Is(e, pgx.ErrNoRows) {
			return nil
		}
		if e != nil {
			return e
		}
		fields, e = q.AddLegacyMetadataFields(ctx, sqlc.AddLegacyMetadataFieldsParams{Tenant: a.Tenant, Dataset: a.Dataset, Builtins: builtins})
		if e != nil {
			return e
		}
		bindings, e = q.AddLegacyMetadataBindings(ctx, sqlc.AddLegacyMetadataBindingsParams{Tenant: a.Tenant, Dataset: a.Dataset, Builtins: builtins})
		return e
	})
	if err != nil {
		return 0, 0, err
	}
	return fields, bindings, nil
}
