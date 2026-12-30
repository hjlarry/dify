package repo

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) QueryImagePreviews(ctx context.Context, tenant, actor string, ids []string) ([]domain.Upload, error) {
	rows, err := sqlc.New(s.Pool).SpaceQueryImagePreviews(ctx, sqlc.SpaceQueryImagePreviewsParams{Tenant: tenant, Actor: actor, Ids: ids})
	if err != nil {
		return nil, err
	}
	files := make([]domain.Upload, len(rows))
	for i, r := range rows {
		files[i] = domain.Upload{ID: r.ID, Name: r.Name, Media: r.Media, Size: int64(r.Size)}
	}
	return files, nil
}
