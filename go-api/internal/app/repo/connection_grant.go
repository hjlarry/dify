package repo

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Do not persist an exchange or refresh completed against a client that was
// disabled, replaced or edited during the external request.
func lockGuestClient(ctx context.Context, q *sqlc.Queries, tenant, name string, c connection.ClientRef) error {
	id, err := provider.ToolID(name)
	if err != nil || id.String() != name || c.Configuration == "" || c.Fingerprint == "" || c.Artifact == "" || id.Check(c.Artifact) != nil {
		return connection.ErrReconnect
	}
	var raw string
	switch c.Source {
	case "workspace":
		raw, err = q.LockGuestWorkspaceClient(ctx, sqlc.LockGuestWorkspaceClientParams{Tenant: tenant, Configuration: c.Configuration, Plugin: id.Plugin, Provider: id.Name})
	case "platform":
		raw, err = q.LockGuestPlatformClient(ctx, sqlc.LockGuestPlatformClientParams{Configuration: c.Configuration, Plugin: id.Plugin, Provider: id.Name})
	default:
		return connection.ErrReconnect
	}
	if err != nil {
		return missing(err, connection.ErrReconnect)
	}
	if *connection.NewClient(c.Source, c.Configuration, raw).Fingerprint != c.Fingerprint {
		return connection.ErrReconnect
	}
	return nil
}

func grantExpiration(ts *int64) pgtype.Timestamp {
	if ts == nil {
		return pgtype.Timestamp{}
	}
	return pgtype.Timestamp{Time: time.Unix(*ts, 0).UTC(), Valid: true}
}

func (s *Store) CommitGuestGrant(ctx context.Context, a connection.Attempt, grant connection.Grant, approval connection.Acceptance) (connection.Summary, error) {
	var out connection.Summary
	if !a.Valid() || grant.Sealed == "" {
		return out, connection.ErrOAuth
	}
	g, c := a.Guest, a.Client
	err := s.mutateGuest(ctx, g, func(q *sqlc.Queries, workflow string) error {
		if err := lockGuestClient(ctx, q, g.Tenant, a.Provider, c); err != nil {
			return err
		}
		var row sqlc.EndUserConnection
		var err error
		if guard := a.Guard; guard != nil {
			row, err = q.RenewGuestGrant(ctx, sqlc.RenewGuestGrantParams{
				Tenant: g.Tenant, Visitor: g.User, Connection: guard.ID, Expected: guard.Revision, Provider: a.Provider,
				Source: c.Source, Configuration: c.Configuration, Client: c.ClientID, Fingerprint: c.Fingerprint, Artifact: c.Artifact,
				Sealed: grant.Sealed, Expires: grantExpiration(grant.Expires), Label: grant.Label})
		} else {
			if _, err = guestPublication(ctx, q, g, workflow, a.Workflow, ""); err != nil {
				return err
			}
			name, e := guestCredentialName(ctx, q, g, a.Provider, "oauth2", a.Name)
			if e != nil {
				return e
			}
			id, e := uuid.NewV7()
			if e != nil {
				return e
			}
			row, err = q.AddGuestGrant(ctx, sqlc.AddGuestGrantParams{
				ID: id.String(), Tenant: g.Tenant, Visitor: g.User, Provider: a.Provider, Name: name,
				Source: c.Source, Configuration: c.Configuration, Client: c.ClientID, Fingerprint: c.Fingerprint, Artifact: c.Artifact,
				Sealed: grant.Sealed, Expires: grantExpiration(grant.Expires), Label: grant.Label})
		}
		if err != nil {
			return missing(err, connection.ErrConflict)
		}
		if err = recordApproval(ctx, q, g, approval); err != nil {
			return err
		}
		out = guestRecord(row).Info
		return nil
	})
	return out, err
}

func (s *Store) CheckGuestGrant(ctx context.Context, g connection.Guest, in connection.OAuthCheck) (connection.Record, error) {
	var result connection.Record
	c, refresh := in.Client, in.Refresh
	if refresh.Sealed == "" && (refresh.Expires != nil || refresh.Label != nil) {
		return result, connection.ErrConfiguration
	}
	err := s.mutateGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		if err := lockGuestClient(ctx, q, g.Tenant, in.Provider, c); err != nil {
			return err
		}
		row, err := q.CheckGuestGrant(ctx, sqlc.CheckGuestGrantParams{
			Tenant: g.Tenant, Visitor: g.User, Connection: in.Guard.ID, Expected: in.Guard.Revision, Provider: in.Provider,
			Source: c.Source, Configuration: c.Configuration, Client: c.ClientID, Fingerprint: c.Fingerprint,
			State: in.State, Sealed: refresh.Sealed, Expires: grantExpiration(refresh.Expires), Label: refresh.Label})
		if err != nil {
			return missing(err, connection.ErrConflict)
		}
		result = guestRecord(row)
		return nil
	})
	return result, err
}
