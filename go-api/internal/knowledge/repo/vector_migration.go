package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) QdrantIndexCollections(ctx context.Context) ([]string, error) {
	return sqlc.New(s.Pool).QdrantIndexCollections(ctx)
}
