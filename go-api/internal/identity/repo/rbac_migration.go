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
