package repo

import (
	"context"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Read the selection and encrypted config in a single snapshot, and release
// the connection before opening the tenant vault or making a network call.
func (s *Store) TraceDestination(ctx context.Context, tenant, app string) (domain.TraceDestination, error) {
	rows, err := sqlc.New(s.Pool).TraceDestinations(ctx, sqlc.TraceDestinationsParams{Tenant: tenant, App: app})
	if err != nil || len(rows) == 0 {
		return domain.TraceDestination{}, err
	}
	policy := domain.ReadTracePolicy(rows[0].Policy)
	if policy.Enabled {
		for _, r := range rows {
			if r.Provider == policy.Provider {
				return domain.TraceDestination{Provider: r.Provider, Config: string(r.Config), Updated: r.UpdatedAt.Time}, nil
			}
		}
	}
	return domain.TraceDestination{}, nil
}
