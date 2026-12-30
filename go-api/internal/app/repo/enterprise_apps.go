package repo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func enterpriseCreator(id pgtype.UUID, name, email *string) any {
	if !id.Valid || name == nil || email == nil {
		return nil
	}
	return domain.View{"id": id.String(), "name": *name, "email": *email}
}

func enterpriseSummary(r sqlc.EnterpriseAppsRow) domain.View {
	return domain.View{
		"id": r.ID, "name": r.Name, "description": r.Description, "mode": r.Mode,
		"icon_type": r.IconType, "icon": r.Icon, "icon_background": r.IconBackground,
		"workspace_id": r.Tenant, "workspace_name": r.WorkspaceName,
		"created_by": enterpriseCreator(r.Creator, r.CreatorName, r.CreatorEmail),
		"created_at": r.CreatedAt.Time.Unix(), "updated_at": r.UpdatedAt.Time.Unix(),
		"invocation_count_24h": r.Invocations,
	}
}

func enterprisePage(f domain.EnterpriseFilter) sqlc.EnterpriseAppsParams {
	return sqlc.EnterpriseAppsParams{Ordering: f.Ordering, Search: f.Search, Workspaces: f.Workspaces, Modes: f.Modes,
		PageOffset: int32((f.Page - 1) * f.Limit), PageLimit: int32(f.Limit),
		Since: pgtype.Timestamp{Time: time.Now().UTC().Add(-24 * time.Hour), Valid: true}}
}

func (s *Store) EnterpriseApps(ctx context.Context, f domain.EnterpriseFilter) (domain.Page, error) {
	q := sqlc.New(s.Pool)
	args := enterprisePage(f)
	rows, err := q.EnterpriseApps(ctx, args)
	if err != nil {
		return domain.Page{}, err
	}
	page := domain.Page{Page: f.Page, Limit: f.Limit, Data: make([]domain.View, 0, len(rows))}
	if len(rows) == 0 && args.PageOffset > 0 {
		args.PageLimit, args.PageOffset = 1, 0
		first, err := q.EnterpriseApps(ctx, args)
		if err != nil {
			return page, err
		}
		if len(first) > 0 {
			page.Total = first[0].Total
		}
	}
	for _, r := range rows {
		page.Total = r.Total
		item := enterpriseSummary(r)
		item["published"] = r.PublishedID != ""
		page.Data = append(page.Data, item)
	}
	page.HasMore = int64(f.Page*f.Limit) < page.Total
	return page, nil
}
