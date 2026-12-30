package repo

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) VisibleSpaces(ctx context.Context, f domain.SpaceFilter) ([]domain.RegisteredSpace, error) {
	rows, err := sqlc.New(s.Pool).VisibleProductSpaces(ctx, sqlc.VisibleProductSpacesParams{Tenant: f.Tenant, Actor: f.Account, Control: f.Control, Creators: f.Creators, Tags: f.Tags})
	if err != nil {
		return nil, err
	}
	spaces := make([]domain.RegisteredSpace, len(rows))
	for i, r := range rows {
		spaces[i] = domain.RegisteredSpace{ID: r.ID, Owner: r.Owner, Remote: r.Remote, Key: r.ProvisioningKey, Role: r.LocalRole,
			State: r.State, Visibility: r.Visibility, Background: r.IconBackground, Version: r.ResourceVersion, Created: r.CreatedAt.Time, Updated: r.UpdatedAt.Time}
	}
	return spaces, nil
}

func (s *Store) SpaceLabels(ctx context.Context, tenant string, ids []string) (map[string]domain.SpaceLabels, error) {
	q := sqlc.New(s.Pool)
	tags, err := productTags(ctx, q, tenant, ids)
	if err != nil {
		return nil, err
	}
	counts, err := q.LinkedSpaceApps(ctx, sqlc.LinkedSpaceAppsParams{Tenant: tenant, Controls: ids})
	if err != nil {
		return nil, err
	}
	labels := make(map[string]domain.SpaceLabels, len(ids))
	for id, rows := range tags {
		labels[id] = domain.SpaceLabels{Tags: rows}
	}
	for _, c := range counts {
		labels[c.Control] = domain.SpaceLabels{Tags: tags[c.Control], Apps: c.Apps}
	}
	return labels, nil
}
