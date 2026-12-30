package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The control plane can retain stale app IDs after an app is removed.
func (s *Store) NetworkApps(ctx context.Context, tenant string, ids []string) (map[string]domain.NetworkApp, error) {
	apps := make(map[string]domain.NetworkApp)
	valid := make([]string, 0, len(ids))
	for _, id := range ids {
		if u, err := uuid.Parse(id); err == nil {
			valid = append(valid, u.String())
		}
	}
	if len(valid) == 0 {
		return apps, nil
	}
	rows, err := sqlc.New(s.pool).NetworkAccessApps(ctx, sqlc.NetworkAccessAppsParams{Tenant: tenant, Ids: valid})
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		a := domain.NetworkApp{ID: row.ID, Name: row.Name, Mode: row.Mode, Icon: row.Icon, IconType: row.IconType, IconBackground: row.IconBackground}
		if row.BoundAgentID != "" {
			a.BoundAgent = &row.BoundAgentID
		}
		apps[a.ID] = a
	}
	return apps, nil
}
