package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func queryItems(content string) []object {
	var raw any
	if json.Unmarshal([]byte(content), &raw) == nil {
		rows, ok := raw.([]any)
		if !ok {
			rows = []any{raw}
		}
		items := make([]object, 0, len(rows))
		for _, entry := range rows {
			row := domain.Child(entry)
			kind := domain.Text(row["content_type"])
			v, ok := row["content"].(string)
			if !ok || kind != "text_query" && kind != "image_query" {
				break
			}
			items = append(items, object{"content_type": kind, "content": v, "file_info": nil})
		}
		if len(items) > 0 && len(items) == len(rows) {
			return items
		}
	}
	return []object{{"content_type": "text_query", "content": content, "file_info": nil}}
}

func (s *Store) History(ctx context.Context, a domain.Scope, f domain.FilterPage) (domain.Page, error) {
	q := sqlc.New(s.Pool)
	n, err := q.DatasetQueryCount(ctx, sqlc.DatasetQueryCountParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return domain.Page{}, err
	}
	rows, err := q.DatasetQueryHistory(ctx, sqlc.DatasetQueryHistoryParams{Tenant: a.Tenant, Dataset: a.Dataset, PageSize: int32(f.Limit), StartAt: f.Offset()})
	if err != nil {
		return domain.Page{}, err
	}
	items := make([]object, 0, len(rows))
	refs := map[string][]object{}
	ids := []string{}
	for _, r := range rows {
		queries := queryItems(r.Content)
		for _, v := range queries {
			if v["content_type"] != "image_query" {
				continue
			}
			id, err := uuid.Parse(domain.Text(v["content"]))
			if err != nil {
				continue
			}
			k := id.String()
			if _, ok := refs[k]; !ok {
				ids = append(ids, k)
			}
			refs[k] = append(refs[k], v)
		}
		items = append(items, object{"id": r.ID, "created_at": r.CreatedAt.Time.Unix(), "created_by": r.Actor, "created_by_role": r.CreatedByRole,
			"source": r.Source, "source_app_id": nullable(r.App), "queries": queries})
	}
	if len(ids) > 0 {
		files, err := q.KnowledgeFileViews(ctx, sqlc.KnowledgeFileViewsParams{Tenant: a.Tenant, Files: ids})
		if err != nil {
			return domain.Page{}, err
		}
		for _, file := range files {
			for _, row := range refs[file.ID] {
				row["file_info"] = file
			}
		}
	}
	return f.Result(n, items), nil
}

func (s *Store) RelatedApps(ctx context.Context, a domain.Scope) ([]object, error) {
	rows, err := sqlc.New(s.Pool).DatasetApps(ctx, sqlc.DatasetAppsParams{Tenant: a.Tenant, Dataset: a.Dataset})
	if err != nil {
		return nil, err
	}
	items := make([]object, 0, len(rows))
	for _, r := range rows {
		items = append(items, object{"id": r.ID, "name": r.Name, "description": r.Description, "mode": r.Mode,
			"icon_type": r.IconType, "icon": r.Icon, "icon_background": r.IconBackground, "icon_url": nil})
	}
	return items, nil
}
