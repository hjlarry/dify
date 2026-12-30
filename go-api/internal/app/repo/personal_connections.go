package repo

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) readGuest(ctx context.Context, g connection.Guest, fn func(*sqlc.Queries, string) error) error {
	return pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		workflow, err := q.VerifyConnectionGuest(ctx, sqlc.VerifyConnectionGuestParams{Tenant: g.Tenant, App: g.App, Visitor: g.User})
		if err != nil {
			return missing(err, connection.ErrIdentity)
		}
		return fn(q, workflow)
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
	return connection.Record{Info: info, Revision: c.Revision, Sealed: c.EncryptedCredentials, ClientRef: connection.ClientRef{Source: value(c.OauthClientSource), ClientID: c.OauthClientID, Configuration: c.OauthClientConfigurationID.String(), Fingerprint: value(c.OauthClientFingerprint), Artifact: value(c.OauthPluginUniqueIdentifier)}}
}

func (s *Store) PersonalConnections(ctx context.Context, g connection.Guest, filter connection.Query) (connection.Page, error) {
	page := connection.Page{Data: []connection.Summary{}}
	if filter.Limit < 1 || filter.Limit > 100 {
		return page, connection.ErrConfiguration
	}
	err := s.readGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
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
	err := s.readGuest(ctx, g, func(q *sqlc.Queries, _ string) error {
		c, err := q.OwnedGuestConnection(ctx, sqlc.OwnedGuestConnectionParams{Tenant: g.Tenant, Visitor: g.User, Connection: id})
		if err != nil {
			return missing(err, connection.ErrNotFound)
		}
		record = guestRecord(c)
		return nil
	})
	return record, err
}

func (s *Store) GuestPublication(ctx context.Context, g connection.Guest, requested, conversation string) (domain.GuestPublication, error) {
	var pub domain.GuestPublication
	err := s.readGuest(ctx, g, func(q *sqlc.Queries, current string) error {
		var err error
		pub, err = guestPublication(ctx, q, g, current, requested, conversation)
		return err
	})
	return pub, err
}

func guestPublication(ctx context.Context, q *sqlc.Queries, g connection.Guest, current, requested, conversation string) (domain.GuestPublication, error) {
	load := func(id string) (domain.GuestPublication, error) {
		var result domain.GuestPublication
		if uuid.Validate(id) != nil {
			return result, connection.ErrRevisionChanged
		}
		row, err := q.GuestWorkflowGraph(ctx, sqlc.GuestWorkflowGraphParams{Workflow: id, App: g.App, Tenant: g.Tenant})
		if err != nil {
			return result, missing(err, connection.ErrRevisionChanged)
		}
		result.Workflow, result.Mode = id, row.Mode
		if json.Unmarshal([]byte(row.Graph), &result.Graph) != nil {
			return result, connection.ErrConfiguration
		}
		return result, nil
	}
	if requested == "" {
		requested = current
	}
	pub, err := load(requested)
	if err != nil {
		return pub, err
	}
	if requested != current {
		latest, err := load(current)
		if err != nil {
			return pub, err
		}
		if !pub.Graph.SameRequirements(latest.Graph) {
			return pub, connection.ErrRevisionChanged
		}
	}
	if conversation != "" {
		if pub.Mode != "advanced-chat" {
			return pub, connection.ErrConfiguration
		}
		_, err := q.GuestConnectionConversation(ctx, sqlc.GuestConnectionConversationParams{App: g.App, Visitor: g.User, Conversation: conversation})
		if err != nil {
			return pub, missing(err, connection.ErrConversation)
		}
	}
	return pub, nil
}
