package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) readGuest(ctx context.Context, g connection.Guest, fn func(*sqlc.Queries) error) error {
	return pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.VerifyConnectionGuest(ctx, sqlc.VerifyConnectionGuestParams{Tenant: g.Tenant, App: g.App, Visitor: g.User}); err != nil {
			return missing(err, connection.ErrIdentity)
		}
		return fn(q)
	})
}

func guestSummary(r sqlc.GuestConnectionPageRow) connection.Summary {
	info := connection.Summary{ID: r.ID, Name: r.Name, Provider: r.Provider, Kind: r.CredentialType, Status: r.Status, AccountLabel: connection.MaskAccount(r.AccountLabel),
		Created: r.CreatedAt.Time.Unix(), Updated: r.UpdatedAt.Time.Unix(), Active: r.LastActiveAt.Time.Unix(), ManualRevocation: r.CredentialType == "api-key"}
	if r.ExpiresAt.Valid {
		ts := r.ExpiresAt.Time.Unix()
		info.Expires = &ts
	}
	if r.CredentialType == "oauth2" && r.Incomplete {
		info.Status = "reconnect_required"
	}
	return info
}

func guestRecord(c sqlc.EndUserConnection) connection.Record {
	info := guestSummary(sqlc.GuestConnectionPageRow{ID: c.ID.String(), Name: c.Name, Provider: c.Provider, CredentialType: c.CredentialType, Status: c.Status, AccountLabel: c.AccountLabel, ExpiresAt: c.ExpiresAt, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, LastActiveAt: c.LastActiveAt, Incomplete: c.OauthClientFingerprint == nil || c.OauthPluginUniqueIdentifier == nil})
	value := func(s *string) string {
		if s == nil {
			return ""
		}
		return *s
	}
	return connection.Record{Info: info, Revision: c.Revision, Sealed: c.EncryptedCredentials, Source: value(c.OauthClientSource), ClientID: value(c.OauthClientID), Configuration: c.OauthClientConfigurationID.String(), Fingerprint: value(c.OauthClientFingerprint), Artifact: value(c.OauthPluginUniqueIdentifier)}
}

func (s *Store) PersonalConnections(ctx context.Context, g connection.Guest, filter connection.Query) (connection.Page, error) {
	page := connection.Page{Data: []connection.Summary{}}
	if filter.Limit < 1 || filter.Limit > 100 {
		return page, connection.ErrConfiguration
	}
	err := s.readGuest(ctx, g, func(q *sqlc.Queries) error {
		rows, err := q.GuestConnectionPage(ctx, sqlc.GuestConnectionPageParams{Tenant: g.Tenant, Visitor: g.User, Provider: filter.Provider, CursorID: filter.Cursor, PageSize: int32(filter.Limit + 1)})
		if err != nil {
			return err
		}
		if len(rows) > filter.Limit {
			page.More = true
			page.Next = &rows[filter.Limit-1].ID
			rows = rows[:filter.Limit]
		}
		for _, row := range rows {
			page.Data = append(page.Data, guestSummary(row))
		}
		return nil
	})
	return page, err
}

func (s *Store) PersonalConnection(ctx context.Context, g connection.Guest, id string) (connection.Record, error) {
	var record connection.Record
	if uuid.Validate(id) != nil {
		return record, connection.ErrNotFound
	}
	err := s.readGuest(ctx, g, func(q *sqlc.Queries) error {
		c, err := q.OwnedGuestConnection(ctx, sqlc.OwnedGuestConnectionParams{Tenant: g.Tenant, Visitor: g.User, Connection: id})
		if err != nil {
			return missing(err, connection.ErrNotFound)
		}
		record = guestRecord(c)
		return nil
	})
	return record, err
}
