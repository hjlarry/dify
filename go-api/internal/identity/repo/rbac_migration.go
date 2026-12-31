package repo

import (
	"context"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The maintenance commands use the first owner membership by join ID,
// including during workspace bootstrap before the account is activated.
func (s *Store) MigrationOwner(ctx context.Context, tenant string) (domain.MemberTarget, error) {
	r, err := sqlc.New(s.pool).RBACMigrationOwner(ctx, tenant)
	if err != nil {
		return domain.MemberTarget{}, notFound(err, domain.ErrMemberMissing)
	}
	return domain.MemberTarget{Tenant: tenant, Actor: r.Account, ActorJoin: r.Membership, ActorRole: "owner"}, nil
}

func (s *Store) MigrationMembers(ctx context.Context, tenant string, after domain.MemberTarget, limit int32) ([]domain.MemberTarget, error) {
	rows, err := sqlc.New(s.pool).RBACMigrationMembers(ctx, sqlc.RBACMigrationMembersParams{Tenant: tenant, AfterTenant: after.Tenant, AfterJoin: after.Join, PageSize: limit})
	if err != nil {
		return nil, err
	}
	out := make([]domain.MemberTarget, len(rows))
	for i, r := range rows {
		out[i] = domain.MemberTarget{Tenant: r.Tenant, Join: r.Membership, Member: r.Account, Role: r.Role}
	}
	return out, nil
}

func (s *Store) MigrationResources(ctx context.Context, f domain.AccessSync, limit int32) ([]domain.AccessSync, error) {
	rows, err := sqlc.New(s.pool).RBACMigrationResources(ctx, sqlc.RBACMigrationResourcesParams{Tenant: f.Tenant, Resource: f.Resource, Kind: f.Kind, AfterID: f.After, PageSize: limit})
	if err != nil {
		return nil, err
	}
	out := make([]domain.AccessSync, len(rows))
	for i, r := range rows {
		out[i] = domain.AccessSync{Tenant: r.Tenant, Resource: r.Resource, Actor: r.Actor, Kind: f.Kind}
	}
	return out, nil
}

func (s *Store) MigrationTenants(ctx context.Context, after string, limit int32) ([]string, error) {
	return sqlc.New(s.pool).RBACMigrationTenants(ctx, sqlc.RBACMigrationTenantsParams{AfterID: after, PageSize: limit})
}

func (s *Store) MigrationAgents(ctx context.Context, tenant, after string, limit int32) ([]domain.LegacyAgent, error) {
	rows, err := sqlc.New(s.pool).RBACMigrationAgents(ctx, sqlc.RBACMigrationAgentsParams{Tenant: tenant, AfterID: after, PageSize: limit})
	if err != nil {
		return nil, err
	}
	out := make([]domain.LegacyAgent, len(rows))
	for i, r := range rows {
		out[i] = domain.LegacyAgent{ID: r.Agent, Creator: r.Creator, BackingApp: r.BackingApp}
	}
	return out, nil
}
