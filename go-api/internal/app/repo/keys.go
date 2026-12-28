package repo

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Keys(ctx context.Context, scope domain.Scope) ([]domain.Key, error) {
	keys := []domain.Key{}
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Mode == "agent" {
			return domain.ErrForbidden
		}
		items, err := q.ListAppKeys(ctx, sqlc.ListAppKeysParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return err
		}
		for _, it := range items {
			k := domain.Key{ID: it.ID, Type: it.Type, Token: it.Token, Datasets: []string{}, Spaces: []string{}, Created: it.CreatedAt.Time.Unix()}
			if it.LastUsedAt.Valid {
				v := it.LastUsedAt.Time.Unix()
				k.LastUsed = &v
			}
			keys = append(keys, k)
		}
		return nil
	})
	return keys, err
}

func (s *Store) CreateKey(ctx context.Context, scope domain.Scope) (domain.Key, error) {
	var key domain.Key
	err := s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Mode == "agent" {
			return domain.ErrForbidden
		}
		keys, err := q.ListAppKeys(ctx, sqlc.ListAppKeysParams{Tenant: scope.Tenant, App: scope.App})
		if err != nil {
			return err
		}
		if len(keys) >= 10 {
			return domain.ErrMaxKeys
		}
		token, err := code(24)
		if err != nil {
			return err
		}
		it, err := q.CreateAppKey(ctx, sqlc.CreateAppKeyParams{Tenant: scope.Tenant, App: scope.App, Token: "app-" + token})
		if err != nil {
			return err
		}
		key = domain.Key{ID: it.ID, Type: it.Type, Token: it.Token, Datasets: []string{}, Spaces: []string{}, Created: it.CreatedAt.Time.Unix()}
		return nil
	})
	return key, err
}

func (s *Store) DeleteKey(ctx context.Context, scope domain.Scope, id string) error {
	return s.withApp(ctx, scope, func(q *sqlc.Queries, app sqlc.LockAppRow) error {
		if app.Mode == "agent" {
			return domain.ErrForbidden
		}
		n, err := q.DeleteAppKey(ctx, sqlc.DeleteAppKeyParams{Tenant: scope.Tenant, App: scope.App, KeyID: id})
		if err == nil && n == 0 {
			return domain.ErrKeyMissing
		}
		return err
	})
}
