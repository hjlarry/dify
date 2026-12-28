package repo

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) BoundNotionPages(ctx context.Context, a domain.Scope) (map[string]bool, error) {
	rows, err := sqlc.New(s.Pool).BoundNotionDocuments(ctx, sqlc.BoundNotionDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return nil, err
	}
	pages := map[string]bool{}
	for _, r := range rows {
		if id := domain.Text(jsonObject([]byte(r.Source))["notion_page_id"]); id != "" {
			pages[id] = true
		}
	}
	return pages, nil
}

// The console sends the complete selection. Keep existing document IDs
// and indexes for retained pages. Only newly selected pages need ingestion.
func (s *Store) selectNotion(ctx context.Context, q *sqlc.Queries, a domain.Scope, sources []domain.DocumentSource) ([]string, []domain.DocumentSource, error) {
	rows, err := q.LockNotionDocuments(ctx, sqlc.LockNotionDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return nil, nil, err
	}
	selected := map[string]bool{}
	for _, source := range sources {
		selected[domain.Text(source.Info["notion_page_id"])] = true
	}
	var kept, removed []string
	bound := map[string]bool{}
	for _, row := range rows {
		id := domain.Text(jsonObject([]byte(row.Source))["notion_page_id"])
		if id == "" {
			return nil, nil, domain.Invalid("Invalid stored Notion page.")
		}
		if selected[id] {
			kept = append(kept, row.ID)
			bound[id] = true
		} else {
			removed = append(removed, row.ID)
		}
	}
	if len(removed) > 0 {
		if err = s.queueRemoval(ctx, q, a, removed); err != nil {
			return nil, nil, err
		}
		if _, err = q.DropDocuments(ctx, sqlc.DropDocumentsParams{Tenant: a.Tenant, Dataset: a.Dataset, Ids: removed}); err != nil {
			return nil, nil, err
		}
	}
	var added []domain.DocumentSource
	for _, source := range sources {
		if !bound[domain.Text(source.Info["notion_page_id"])] {
			added = append(added, source)
		}
	}
	return kept, added, nil
}
