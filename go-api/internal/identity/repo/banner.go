package repo

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ExploreBanners(ctx context.Context, language string) ([]domain.ExploreBanner, error) {
	rows, err := sqlc.New(s.pool).ExploreBanners(ctx, language)
	if err != nil {
		return nil, err
	}
	result := make([]domain.ExploreBanner, 0, len(rows))
	for _, row := range rows {
		var content domain.BannerContent
		if err := json.Unmarshal(row.Content, &content); err != nil {
			return nil, err
		}
		if content.Title == "" || content.Image == "" {
			return nil, errors.New("invalid explore banner")
		}
		result = append(result, domain.ExploreBanner{ID: row.ID, Content: content, Link: row.Link, Sort: row.Sort, Status: row.Status, CreatedAt: naiveTimestamp(row.CreatedAt.Time)})
	}
	return result, nil
}
