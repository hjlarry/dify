package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) UnregisteredObjects(ctx context.Context, keys []string) ([]string, error) {
	return sqlc.New(s.Pool).UnregisteredObjects(ctx, keys)
}
