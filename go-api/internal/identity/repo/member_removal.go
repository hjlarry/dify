package repo

import (
	"context"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// RemoveMember holds the tenant lock until both the authorization revisions and
// the invitation invalidation have succeeded. A failed invalidation rolls back
// the deletion. An uncertain commit can only leave the old invitation revoked.
func (s *Store) RemoveMember(ctx context.Context, m domain.MemberTarget, rbac bool, revoke func(context.Context) error) error {
	if err := m.CanRemove(rbac); err != nil {
		return err
	}
	if revoke == nil {
		return domain.ErrUnavailable
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		owner, err := lockMemberChange(ctx, q, m)
		if err != nil {
			return err
		}
		if owner == "" || owner == m.Member {
			return domain.ErrMembershipChanged
		}
		status, err := q.LockAccount(ctx, m.Member)
		if err != nil {
			return err
		}
		if status != m.Status {
			return domain.ErrMembershipChanged
		}
		if err = q.TransferMemberApps(ctx, sqlc.TransferMemberAppsParams{Tenant: m.Tenant, Owner: owner, Member: m.Member}); err != nil {
			return err
		}
		if err = q.TransferMemberDatasets(ctx, sqlc.TransferMemberDatasetsParams{Tenant: m.Tenant, Owner: owner, Member: m.Member}); err != nil {
			return err
		}
		spaces, err := advanceMembership(ctx, q, m.Tenant)
		if err != nil {
			return err
		}
		for i := range spaces {
			if err = removeSpaceMember(ctx, q, m, owner, &spaces[i]); err != nil {
				return err
			}
		}
		if err = queueMemberRevokes(ctx, q, m.Tenant, spaces, []string{m.Member}, "workspace_membership_removed"); err != nil {
			return err
		}
		n, err := q.DeleteWorkspaceMember(ctx, sqlc.DeleteWorkspaceMemberParams{Tenant: m.Tenant, Member: m.Member, Membership: m.Join})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrMembershipChanged
		}
		return revoke(ctx)
	})
}

func removeSpaceMember(ctx context.Context, q *sqlc.Queries, m domain.MemberTarget, owner string, space *sqlc.LockMembershipSpacesRow) error {
	n, err := q.RevokeSpaceMember(ctx, sqlc.RevokeSpaceMemberParams{Tenant: m.Tenant, Control: space.ID, Member: m.Member, Actor: m.Actor})
	if err != nil {
		return err
	}
	if space.Owner == m.Member {
		// The revoke command must carry the NEW version after transferring ownership.
		space.ResourceVersion, err = q.TransferMemberSpace(ctx, sqlc.TransferMemberSpaceParams{Tenant: m.Tenant, Control: space.ID, Member: m.Member, Owner: owner})
		if err != nil {
			return err
		}
		if err = q.EnsureOwnerPermission(ctx, sqlc.EnsureOwnerPermissionParams{Tenant: m.Tenant, Control: space.ID, Owner: owner, Actor: m.Actor}); err != nil {
			return err
		}
	} else if n == 0 {
		return nil
	}
	n, err = q.AdvanceMemberSpaceACL(ctx, sqlc.AdvanceMemberSpaceACLParams{Tenant: m.Tenant, Control: space.ID})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrUnavailable
	}
	return nil
}
