package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) mutateGuest(ctx context.Context, g connection.Guest, change func(*sqlc.Queries, string) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		workflow, err := q.LockConnectionGuest(ctx, sqlc.LockConnectionGuestParams{Tenant: g.Tenant, App: g.App, Visitor: g.User})
		if err != nil {
			return missing(err, connection.ErrIdentity)
		}
		return change(q, workflow)
	})
}

func recordApproval(ctx context.Context, q *sqlc.Queries, g connection.Guest, a connection.Acceptance) error {
	if uuid.Validate(a.Revision) != nil || a.Source == a.Revision || a.Source != "" && uuid.Validate(a.Source) != nil {
		return connection.ErrRevisionChanged
	}
	id, err := uuid.NewV7()
	if err != nil {
		return err
	}
	reason := "approved"
	if a.Source != "" {
		reason = "inherited"
	}
	err = q.AcceptGuestRevision(ctx, sqlc.AcceptGuestRevisionParams{ID: id.String(), Tenant: g.Tenant, App: g.App, Visitor: g.User, Revision: a.Revision, Source: a.Source, Reason: reason})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23503" {
		return connection.ErrRevisionChanged
	}
	return err
}

func guestCredentialName(ctx context.Context, q *sqlc.Queries, g connection.Guest, provider, kind, name string) (string, error) {
	if name != "" {
		return name, nil
	}
	names, err := q.GuestCredentialNames(ctx, sqlc.GuestCredentialNamesParams{Tenant: g.Tenant, Visitor: g.User, Provider: provider, Kind: kind})
	if err != nil {
		return "", err
	}
	return connection.NextName(kind, names), nil
}

func (s *Store) CreatePersonalKey(ctx context.Context, g connection.Guest, input connection.NewKey) (connection.Summary, error) {
	var out connection.Summary
	if input.Sealed == "" || input.Workflow == "" || input.Provider == "" {
		return out, connection.ErrConfiguration
	}
	err := s.mutateGuest(ctx, g, func(q *sqlc.Queries, workflow string) error {
		if _, err := guestPublication(ctx, q, g, workflow, input.Workflow, ""); err != nil {
			return err
		}
		name, err := guestCredentialName(ctx, q, g, input.Provider, "api-key", input.Name)
		if err != nil {
			return err
		}
		id, err := uuid.NewV7()
		if err != nil {
			return err
		}
		row, err := q.AddGuestAPIKey(ctx, sqlc.AddGuestAPIKeyParams{ID: id.String(), Tenant: g.Tenant, Visitor: g.User, Provider: input.Provider, Sealed: input.Sealed, Name: name})
		if err != nil {
			return err
		}
		if err := recordApproval(ctx, q, g, input.Approval); err != nil {
			return err
		}
		out = guestRecord(row).Info
		return nil
	})
	return out, err
}

func (s *Store) UpdatePersonalConnection(ctx context.Context, g connection.Guest, guard connection.Guard, change connection.Change) (connection.Record, error) {
	var out connection.Record
	err := s.mutateGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		if change.Sealed != "" && change.Approval.Revision == "" {
			return connection.ErrRevisionChanged
		}
		if change.Name == "" && change.Sealed == "" && change.State == "" && !change.Touch {
			row, err := q.OwnedGuestConnection(ctx, sqlc.OwnedGuestConnectionParams{Tenant: g.Tenant, Visitor: g.User, Connection: guard.ID})
			if err != nil {
				return missing(err, connection.ErrConflict)
			}
			if row.Revision != guard.Revision {
				return connection.ErrConflict
			}
			out = guestRecord(row)
			if change.Approval.Revision != "" {
				return recordApproval(ctx, q, g, change.Approval)
			}
			return nil
		}
		row, err := q.UpdateGuestConnection(ctx, sqlc.UpdateGuestConnectionParams{Tenant: g.Tenant, Visitor: g.User, Connection: guard.ID, Expected: guard.Revision, Name: change.Name, Sealed: change.Sealed, State: change.State, Touch: change.Touch})
		if err != nil {
			return missing(err, connection.ErrConflict)
		}
		if change.Approval.Revision != "" {
			if err := recordApproval(ctx, q, g, change.Approval); err != nil {
				return err
			}
		}
		out = guestRecord(row)
		return nil
	})
	return out, err
}

func (s *Store) DeletePersonalConnection(ctx context.Context, g connection.Guest, guard connection.Guard) error {
	return s.mutateGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		count, err := q.DeleteGuestConnection(ctx, sqlc.DeleteGuestConnectionParams{Tenant: g.Tenant, Visitor: g.User, Connection: guard.ID, Expected: guard.Revision})
		if err != nil {
			return err
		}
		if count != 1 {
			return connection.ErrConflict
		}
		return nil
	})
}

// Usage is separate from credential changes. Concurrent invocations of one
// shared connection must not invalidate each other's credential revisions.
func (s *Store) RecordGuestUse(ctx context.Context, g connection.Guest, guard connection.Guard) error {
	return s.mutateGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		n, err := q.RecordGuestToolUse(ctx, sqlc.RecordGuestToolUseParams{Tenant: g.Tenant, Visitor: g.User, Connection: guard.ID, Expected: guard.Revision})
		if err != nil {
			return err
		}
		if n != 1 {
			return connection.ErrConflict
		}
		return nil
	})
}
