package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Keep authentication, scope reads and the last-used update under the
// token lock. A concurrent edit or revocation must not split the snapshot.
func (s *Store) AuthenticatePersonal(ctx context.Context, token string, verify func(string, string) bool) (domain.PersonalGrant, error) {
	var g domain.PersonalGrant
	if s.pool == nil {
		return g, domain.ErrUnavailable
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		t, err := q.LockPersonalCredential(ctx, token)
		if err != nil {
			return notFound(err, domain.ErrPersonalInvalid)
		}
		if !verify(t.Account, t.SecretDigest) {
			return domain.ErrPersonalInvalid
		}
		grants, err := q.PersonalGrantRows(ctx, sqlc.PersonalGrantRowsParams{Token: token, Account: t.Account})
		if err != nil {
			return err
		}
		g.Account, g.Token = t.Account, token
		g.WorkspaceMode, g.ResourceMode = t.WorkspaceScopeMode, t.ResourceScopeMode
		for _, r := range grants {
			if r.Kind == "" {
				g.Workspaces = append(g.Workspaces, r.Tenant)
			} else {
				g.Resources = append(g.Resources, domain.PersonalRef{Kind: r.Kind, ID: r.Resource})
				g.ResourceWorkspaces = append(g.ResourceWorkspaces, r.Tenant)
			}
		}
		if g.PersonalScopes.Normalize() != nil {
			return domain.ErrPersonalInvalid
		}
		n, err := q.TouchPersonalCredential(ctx, sqlc.TouchPersonalCredentialParams{Token: token, Account: t.Account})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrPersonalInvalid
		}
		return nil
	})
	if err != nil {
		return domain.PersonalGrant{}, err
	}
	return g, nil
}
