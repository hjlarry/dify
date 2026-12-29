package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) LogIdentities(ctx context.Context, sc domain.Scope, surface, mode, keyword string) ([]domain.View, error) {
	params := sqlc.SearchLogIdentitiesParams{Surface: surface, App: sc.App, Tenant: sc.Tenant, Agent: sc.Agent, Mode: mode, Keyword: keyword}
	if id, err := uuid.Parse(keyword); err == nil {
		params.ExactID = id.String()
	}
	rows, err := sqlc.New(s.Pool).SearchLogIdentities(ctx, params)
	if err != nil {
		return nil, err
	}
	out := make([]domain.View, len(rows))
	for i, r := range rows {
		out[i] = domain.View{"id": r.ID, "label": r.Label, "source": r.Source}
	}
	return out, nil
}
