package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/spaceaccess"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) EditableSpace(ctx context.Context, a domain.SpaceSubject) (string, error) {
	var remote string
	err := s.administer(ctx, a, commercial.SpaceEdit, false, func(_ *sqlc.Queries, r sqlc.AdministerSpaceRow) error { remote = r.Remote; return nil })
	return remote, err
}

func (s *Store) SetSpaceVisibility(ctx context.Context, a domain.SpaceSubject, visibility string) error {
	if visibility != "only_me" && visibility != "partial_members" && visibility != "all_team_members" {
		return domain.ErrProductRequest
	}
	return s.administer(ctx, a, commercial.SpaceConfigure, true, func(q *sqlc.Queries, r sqlc.AdministerSpaceRow) error {
		if r.Visibility == visibility {
			return nil
		}
		if err := q.SetSpaceVisibility(ctx, sqlc.SetSpaceVisibilityParams{Tenant: a.Tenant, Control: a.Control, Visibility: visibility}); err != nil {
			return err
		}
		if err := advancePolicy(ctx, q, a, 1, 0); err != nil {
			return err
		}
		if r.Visibility == "only_me" || visibility == "all_team_members" {
			return nil
		}

		members, err := q.ListSpaceMembers(ctx, sqlc.ListSpaceMembersParams{Tenant: a.Tenant, Control: a.Control})
		if err != nil {
			return err
		}
		retained := map[string]bool{"dify-account:" + r.Owner: true}
		var removed []string
		for _, m := range members {
			if m.Account == r.Owner || m.Status != "active" {
				continue
			}
			principal := "dify-account:" + m.Account
			if visibility == "partial_members" {
				retained[principal] = true
			} else {
				removed = append(removed, principal)
			}
		}
		r.ResourceVersion++
		if r.Visibility == "all_team_members" {
			return spaceaccess.QueueVisibilityLoss(ctx, q, a.Tenant, revocationSpace(r), retained)
		}
		if len(removed) > 0 {
			return spaceaccess.Queue(ctx, q, a.Tenant, revocationSpace(r), "interactive", removed, "visibility_narrowed")
		}
		return nil
	})
}

func (s *Store) SetSpaceBackground(ctx context.Context, a domain.SpaceSubject, background string) error {
	return s.administer(ctx, a, commercial.SpaceEdit, true, func(q *sqlc.Queries, _ sqlc.AdministerSpaceRow) error {
		return q.SetSpaceBackground(ctx, sqlc.SetSpaceBackgroundParams{Tenant: a.Tenant, Control: a.Control, Background: background})
	})
}

// An upstream reply may arrive after another writer or a registration change.
func (s *Store) AdvanceSpaceRevision(ctx context.Context, a domain.SpaceSubject, remote string, revision int64) error {
	if revision < 1 || uuid.Validate(remote) != nil {
		return domain.ErrProductOperation
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		current, err := q.LockSpaceRegistration(ctx, sqlc.LockSpaceRegistrationParams{Tenant: a.Tenant, Control: a.Control, Remote: remote})
		if err != nil {
			return missing(err, domain.ErrProductOperation)
		}
		if current >= revision {
			return nil
		}
		return q.AdvanceSpaceRevision(ctx, sqlc.AdvanceSpaceRevisionParams{Tenant: a.Tenant, Control: a.Control, Revision: revision})
	})
}
