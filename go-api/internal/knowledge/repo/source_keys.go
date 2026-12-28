package repo

import (
	"context"
	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SourceKeys(ctx context.Context, tenant string) ([]domain.Object, error) {
	rows, err := sqlc.New(s.Pool).SourceKeyBindings(ctx, tenant)
	if err != nil {
		return nil, err
	}
	out := make([]domain.Object, len(rows))
	for i, r := range rows {
		out[i] = domain.Object{"id": r.ID, "category": r.Category, "provider": r.Provider, "created_at": timestamp(r.CreatedAt), "updated_at": timestamp(r.UpdatedAt), "disabled": false}
	}
	return out, nil
}
func (s *Store) AddSourceKey(ctx context.Context, tenant, category, provider, sealed string) error {
	return sqlc.New(s.Pool).AddSourceKeyBinding(ctx, sqlc.AddSourceKeyBindingParams{ID: uuid.NewString(), Tenant: tenant, Category: category, Provider: provider, Sealed: sealed})
}
func (s *Store) DeleteSourceKey(ctx context.Context, tenant, id string) error {
	if uuid.Validate(id) != nil {
		return domain.ErrBindingMissing
	}
	return sqlc.New(s.Pool).DeleteSourceKeyBinding(ctx, sqlc.DeleteSourceKeyBindingParams{Tenant: tenant, ID: id})
}
