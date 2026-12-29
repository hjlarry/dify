package repo

import (
	"context"
	"encoding/json"
	"math"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) OpenApps(ctx context.Context, f domain.OpenAppsFilter) ([]domain.OpenApp, int, error) {
	if f.Page < 1 || f.Limit < 1 || f.Limit > 100 {
		return nil, 0, domain.ErrInvalid
	}
	if len(f.Workspaces) == 0 || !f.AllApps && len(f.Bound) == 0 {
		return []domain.OpenApp{}, 0, nil
	}
	spaces, err := json.Marshal(f.Workspaces)
	if err != nil {
		return nil, 0, err
	}
	args := sqlc.OpenAppsParams{Account: f.Account, Workspaces: spaces, AllApps: f.AllApps, Bound: f.Bound, Mode: f.Mode, Search: f.Search, ExactID: f.ExactID, PageSize: int32(f.Limit)}
	if int64(f.Page-1) > math.MaxInt64/int64(f.Limit) {
		args.StartAt = math.MaxInt64
	} else {
		args.StartAt = int64(f.Page-1) * int64(f.Limit)
	}
	q := sqlc.New(s.Pool)
	rows, err := q.OpenApps(ctx, args)
	if err != nil {
		return nil, 0, err
	}
	if len(rows) == 0 && args.StartAt > 0 {
		args.StartAt, args.PageSize = 0, 1
		first, err := q.OpenApps(ctx, args)
		if err != nil {
			return nil, 0, err
		}
		if len(first) > 0 {
			return []domain.OpenApp{}, int(first[0].Total), nil
		}
	}
	apps := make([]domain.OpenApp, len(rows))
	total := 0
	for i, row := range rows {
		total = int(row.Total)
		apps[i] = domain.OpenApp{ID: row.ID, Name: row.Name, Description: row.Description, Mode: row.Mode, Tenant: row.Tenant, WorkspaceName: row.WorkspaceName, UpdatedAt: row.UpdatedAt.Time}
	}
	return apps, total, nil
}

func (s *Store) ExternalApps(ctx context.Context, refs []commercial.ExternalApp) ([]domain.OpenApp, error) {
	if len(refs) == 0 {
		return []domain.OpenApp{}, nil
	}
	raw, err := json.Marshal(refs)
	if err != nil {
		return nil, err
	}
	rows, err := sqlc.New(s.Pool).ExternalApps(ctx, raw)
	if err != nil {
		return nil, err
	}
	result := make([]domain.OpenApp, len(rows))
	for i, row := range rows {
		result[i] = domain.OpenApp{ID: row.ID, Name: row.Name, Description: row.Description, Mode: row.Mode, Tenant: row.Tenant, WorkspaceName: row.WorkspaceName, UpdatedAt: row.UpdatedAt.Time}
	}
	return result, nil
}

func (s *Store) PublicAppInfo(ctx context.Context, tenant, app string) (domain.View, error) {
	r, err := sqlc.New(s.Pool).PublicAppInfo(ctx, sqlc.PublicAppInfoParams{Tenant: tenant, App: app})
	if err != nil {
		return nil, missing(err, domain.ErrMissing)
	}
	return domain.View{"name": r.Name, "mode": r.Mode, "description": r.Description, "tags": r.Tags, "author_name": r.AuthorName}, nil
}

func (s *Store) OpenSettings(ctx context.Context, scope domain.Scope, mode string) (domain.OpenSettings, error) {
	return readSettings(ctx, sqlc.New(s.Pool), scope, mode)
}

func readSettings(ctx context.Context, q *sqlc.Queries, scope domain.Scope, mode string) (domain.OpenSettings, error) {
	row, err := q.OpenSettings(ctx, sqlc.OpenSettingsParams{Tenant: scope.Tenant, App: scope.App, Mode: mode})
	if err != nil {
		return domain.OpenSettings{}, missing(err, domain.ErrMissing)
	}
	out := domain.OpenSettings{APIEnabled: row.EnableApi, SiteEnabled: row.EnableSite, Ready: row.AccessReady, RPM: row.ApiRpm, RPH: row.ApiRph, KeyCount: row.ApiKeyCount}
	if err = json.Unmarshal(row.Info, &out.Info); err != nil {
		return domain.OpenSettings{}, err
	}
	if err = json.Unmarshal(row.Site, &out.Site); err != nil {
		return domain.OpenSettings{}, err
	}
	if row.Mode != "agent" {
		delete(out.Info, "role")
	}
	if row.Mode == "workflow" {
		delete(out.Info, "use_icon_as_answer_icon")
		for _, k := range []string{"chat_color_theme", "chat_color_theme_inverted", "use_icon_as_answer_icon", "input_placeholder"} {
			delete(out.Site, k)
		}
	}
	if row.Mode != "workflow" && row.Mode != "advanced-chat" {
		delete(out.Site, "show_workflow_steps")
	}
	return out, nil
}
