package repo

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) CountMembers(ctx context.Context, tenant string) (int64, error) {
	return sqlc.New(s.pool).CountMembers(ctx, tenant)
}

// PrepareInvitation compares the account with the identity used for admission
// (including the license and freeze checks). Standard invitations reserve no
// membership until acceptance. RBAC needs a local membership to bind roles.
func (s *Store) PrepareInvitation(ctx context.Context, sc domain.ConsoleSubject, in domain.PrepareInvitation) (domain.PreparedInvitation, error) {
	var out domain.PreparedInvitation
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockInvitedWorkspace(ctx, sc.ID); err != nil {
			return notFound(err, domain.ErrNoWorkspace)
		}
		actor, err := q.LockInviter(ctx, sqlc.LockInviterParams{Tenant: sc.ID, Actor: sc.AccountID})
		if err != nil {
			return notFound(err, domain.ErrMemberDenied)
		}
		if !in.RBAC && actor.Role != "owner" && actor.Role != "admin" {
			return domain.ErrMemberDenied
		}
		if in.Account.ID == sc.AccountID {
			return domain.ErrMemberSelf
		}
		if in.Account.ID != "" {
			if _, err = q.LockAccount(ctx, in.Account.ID); err != nil {
				return notFound(err, domain.ErrMembershipChanged)
			}
		}
		if in.Account.ID == "" {
			if err = q.LockNormalizedEmail(ctx, domain.NormalizedEmail(in.Email)); err != nil {
				return err
			}
		}
		a, err := inviteAccount(ctx, q, sc.ID, in.Email)
		if err != nil {
			return err
		}
		if a != in.Account {
			return domain.ErrMembershipChanged
		}
		created := a.ID == ""
		if created {
			email := strings.ToLower(in.Email)
			language, zone := domain.LanguageZone(in.Language)
			name, _, _ := strings.Cut(email, "@")
			a = domain.InviteAccount{ID: uuid.NewString(), Status: "pending", Email: email, Language: language}
			n, err := q.InsertInviteAccount(ctx, sqlc.InsertInviteAccountParams{Account: a.ID, Email: a.Email, Normalized: domain.NormalizedEmail(email), Name: name, Language: language, Zone: zone})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrMembershipChanged
			}
		} else if a.Role != "" && a.Status != "pending" {
			return domain.ErrAlreadyMember
		}
		if in.RBAC && a.Role == "" {
			if err = q.AcceptMembership(ctx, sqlc.AcceptMembershipParams{Tenant: sc.ID, Account: a.ID, Role: "normal"}); err != nil {
				return err
			}
			if _, err = advanceMembership(ctx, q, sc.ID); err != nil {
				return err
			}
			if created {
				if _, err = selectWorkspace(ctx, q, a.ID, sc.ID); err != nil {
					return err
				}
			}
		}
		out = domain.PreparedInvitation{Recipient: a, Inviter: actor.Inviter, Workspace: actor.Workspace}
		return nil
	})
	return out, err
}
