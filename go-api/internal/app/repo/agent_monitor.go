package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) AgentLogApps(ctx context.Context, sc domain.Scope) ([]domain.LogIdentity, error) {
	rows, err := sqlc.New(s.Pool).AgentLogApps(ctx, sqlc.AgentLogAppsParams{Tenant: sc.Tenant, Agent: sc.Agent, App: sc.App})
	if err != nil {
		return nil, err
	}
	apps := make([]domain.LogIdentity, len(rows))
	for i, r := range rows {
		apps[i] = domain.LogIdentity{ID: r.ID, Name: r.Name, IconType: r.IconType, Icon: r.Icon, Background: r.IconBackground}
	}
	return apps, nil
}

func (s *Store) AgentLogCallers(ctx context.Context, sc domain.Scope, f domain.Filter) ([]domain.LogIdentity, error) {
	if !f.Unrestricted && len(f.Permitted) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New(s.Pool).AgentLogCallers(ctx, sqlc.AgentLogCallersParams{Tenant: sc.Tenant, Agent: sc.Agent, App: sc.App, Unrestricted: f.Unrestricted, Permitted: f.Permitted})
	if err != nil {
		return nil, err
	}
	callers := make([]domain.LogIdentity, len(rows))
	for i, r := range rows {
		if r.IconType != nil && *r.IconType == "image" && !r.OwnsIcon {
			r.Icon = nil
		}
		callers[i] = domain.LogIdentity{ID: r.ID, Name: r.Name, IconType: r.IconType, Icon: r.Icon, Background: r.IconBackground}
	}
	return callers, nil
}
