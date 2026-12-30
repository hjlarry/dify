package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func productTags(ctx context.Context, q *sqlc.Queries, tenant string, controls []string) (map[string][]domain.SpaceTag, error) {
	rows, err := q.ProductSpaceTags(ctx, sqlc.ProductSpaceTagsParams{Tenant: tenant, Controls: controls})
	if err != nil {
		return nil, err
	}
	tags := make(map[string][]domain.SpaceTag, len(controls))
	for _, id := range controls {
		tags[id] = []domain.SpaceTag{}
	}
	for _, row := range rows {
		tags[row.Control] = append(tags[row.Control], domain.SpaceTag{ID: row.ID, Name: row.Name, Type: "knowledge"})
	}
	return tags, nil
}

// A replacement returns the first occurrence of each requested tag in
// request order. Subsequent reads use the workspace's creation order.
func (s *Store) SpaceTags(ctx context.Context, a domain.SpaceSubject, replace []string) ([]domain.SpaceTag, error) {
	action := commercial.SpaceRead
	if replace != nil {
		action = commercial.SpaceEdit
	}
	var result []domain.SpaceTag
	err := s.administer(ctx, a, action, replace != nil, func(q *sqlc.Queries, _ sqlc.AdministerSpaceRow) error {
		if replace == nil {
			tags, err := productTags(ctx, q, a.Tenant, []string{a.Control})
			result = tags[a.Control]
			return err
		}
		if len(replace) > 100 {
			return domain.ErrProductRequest
		}
		seen := map[string]bool{}
		ids := make([]string, 0, len(replace))
		for _, id := range replace {
			v, err := uuid.Parse(id)
			if err != nil || v.String() != id {
				return domain.ErrProductTags
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		rows, err := q.SelectedSpaceTags(ctx, sqlc.SelectedSpaceTagsParams{Tenant: a.Tenant, Tags: ids})
		if err != nil {
			return err
		}
		if len(rows) != len(ids) {
			return domain.ErrProductTags
		}
		if err = q.RemoveSpaceTags(ctx, sqlc.RemoveSpaceTagsParams{Tenant: a.Tenant, Control: a.Control, Tags: ids}); err != nil {
			return err
		}
		if err = q.AssignSpaceTags(ctx, sqlc.AssignSpaceTagsParams{Tenant: a.Tenant, Control: a.Control, Actor: a.Account, Tags: ids}); err != nil {
			return err
		}
		result = make([]domain.SpaceTag, len(rows))
		for i, row := range rows {
			result[i] = domain.SpaceTag{ID: row.ID, Name: row.Name, Type: "knowledge"}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
