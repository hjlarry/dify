package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func memberTarget(ctx context.Context, q *sqlc.Queries, tenant, actor, member string) (domain.MemberTarget, error) {
	if uuid.Validate(tenant) != nil || uuid.Validate(actor) != nil || uuid.Validate(member) != nil {
		return domain.MemberTarget{}, domain.ErrMemberMissing
	}
	row, err := q.MemberMutationTarget(ctx, sqlc.MemberMutationTargetParams{Tenant: tenant, Actor: actor, Member: member})
	if err != nil {
		return domain.MemberTarget{}, notFound(err, domain.ErrMemberMissing)
	}
	return domain.MemberTarget{Tenant: tenant, Actor: actor, ActorRole: row.ActorRole, ActorJoin: row.ActorMembership,
		Member: member, Role: row.Role, Join: row.Membership, Email: row.Email, Status: row.Status}, nil
}

func (s *Store) MemberTarget(ctx context.Context, tenant, actor, member string) (domain.MemberTarget, error) {
	return memberTarget(ctx, sqlc.New(s.pool), tenant, actor, member)
}

func lockMemberChange(ctx context.Context, q *sqlc.Queries, target domain.MemberTarget) (string, error) {
	if _, err := q.LockInvitedWorkspace(ctx, target.Tenant); err != nil {
		return "", notFound(err, domain.ErrMemberMissing)
	}
	joins, err := q.LockMemberMutation(ctx, sqlc.LockMemberMutationParams{Tenant: target.Tenant, Accounts: []string{target.Actor, target.Member}})
	if err != nil {
		return "", err
	}
	current, err := memberTarget(ctx, q, target.Tenant, target.Actor, target.Member)
	if err != nil {
		return "", err
	}
	if current != target {
		return "", domain.ErrMembershipChanged
	}
	owner := ""
	for _, j := range joins {
		if j.Role == "owner" {
			if owner != "" {
				return "", domain.ErrMembershipChanged
			}
			owner = j.Account
		}
	}
	return owner, nil
}

func (s *Store) ChangeMemberRole(ctx context.Context, target domain.MemberTarget, role string, rbac bool) error {
	if err := target.CanChangeRole(role, rbac); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		owner, err := lockMemberChange(ctx, q, target)
		if err != nil {
			return err
		}
		change := func(id, join, oldRole, newRole string) error {
			n, err := q.ChangeWorkspaceRole(ctx, sqlc.ChangeWorkspaceRoleParams{Tenant: target.Tenant, Account: id, Membership: join, Previous: oldRole, NewRole: newRole})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrMembershipChanged
			}
			return nil
		}
		affected := []string{target.Member}
		if role == "owner" {
			if owner != target.Actor {
				return domain.ErrMembershipChanged
			}
			if err = change(owner, target.ActorJoin, "owner", "normal"); err != nil {
				return err
			}
			affected = append(affected, owner)
		}
		if err = change(target.Member, target.Join, target.Role, role); err != nil {
			return err
		}
		spaces, err := advanceMembership(ctx, q, target.Tenant)
		if err != nil {
			return err
		}
		return queueMemberRevokes(ctx, q, target.Tenant, spaces, affected, "workspace_role_changed")
	})
}

// InvalidateRoles runs only after a successful enterprise mutation. A role
// definition affects every member. A binding affects just the named account.
func (s *Store) InvalidateRoles(ctx context.Context, tenant, member string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockInvitedWorkspace(ctx, tenant); err != nil {
			return notFound(err, domain.ErrMembershipChanged)
		}
		spaces, err := advanceMembership(ctx, q, tenant)
		if err != nil {
			return err
		}
		if member != "" {
			return queueMemberRevokes(ctx, q, tenant, spaces, []string{member}, "workspace_role_changed")
		}
		return queueMemberRevokes(ctx, q, tenant, spaces, nil, "workspace_rbac_role_changed")
	})
}

// JoinWorkspaceMember serializes the upsert with removal and invitations.
// The administrative endpoint never changes the user's current workspace.
func (s *Store) JoinWorkspaceMember(ctx context.Context, m domain.InnerMember) (bool, error) {
	if err := m.ValidateRole(); err != nil {
		return false, err
	}
	tenant, err := uuid.Parse(m.Tenant)
	if err != nil {
		return false, domain.ErrNoWorkspace
	}
	m.Tenant = tenant.String()
	created := false
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockInvitedWorkspace(ctx, m.Tenant); err != nil {
			return notFound(err, domain.ErrNoWorkspace)
		}
		id, err := uuid.Parse(m.Account)
		if err != nil {
			return domain.ErrAccountMissing
		}
		m.Account = id.String()
		account, err := q.LockActivationAccount(ctx, m.Account)
		if err != nil {
			return notFound(err, domain.ErrAccountMissing)
		}
		if account.Email != m.Email {
			return domain.ErrAccountMissing
		}
		rows, err := q.LockMemberMutation(ctx, sqlc.LockMemberMutationParams{Tenant: m.Tenant, Accounts: []string{m.Account}})
		if err != nil {
			return err
		}
		var join, previous string
		for _, row := range rows {
			if row.Account == m.Account {
				join, previous = row.Membership, row.Role
				break
			}
		}
		if account.Status == "uninitialized" {
			if err = q.ActivateJoinedAccount(ctx, m.Account); err != nil {
				return err
			}
		}
		created = join == ""
		switch {
		case created:
			err = q.AcceptMembership(ctx, sqlc.AcceptMembershipParams{Tenant: m.Tenant, Account: m.Account, Role: m.Role})
		case previous == m.Role:
			return nil
		default:
			var n int64
			n, err = q.ChangeWorkspaceRole(ctx, sqlc.ChangeWorkspaceRoleParams{Tenant: m.Tenant, Account: m.Account, Membership: join, Previous: previous, NewRole: m.Role})
			if err == nil && n != 1 {
				return domain.ErrMembershipChanged
			}
		}
		if err != nil {
			return err
		}
		spaces, err := advanceMembership(ctx, q, m.Tenant)
		if err != nil || created {
			return err
		}
		return queueMemberRevokes(ctx, q, m.Tenant, spaces, []string{m.Account}, "workspace_role_changed")
	})
	return created && err == nil, err
}
