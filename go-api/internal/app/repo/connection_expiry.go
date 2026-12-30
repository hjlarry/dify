package repo

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/app/domain/connection"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) InactiveGuests(ctx context.Context, before time.Time, after connection.Inactive, batch int) ([]connection.Inactive, error) {
	if before.IsZero() || batch <= 0 || batch > 1000 {
		return nil, connection.ErrConfiguration
	}
	rows, err := sqlc.New(s.Pool).InactiveGuestConnections(ctx, sqlc.InactiveGuestConnectionsParams{
		Cutoff: pgtype.Timestamp{Time: before.UTC(), Valid: true}, CursorID: after.ID,
		Activity: pgtype.Timestamp{Time: after.Activity.UTC(), Valid: after.ID != ""}, Batch: int32(batch)})
	if err != nil {
		return nil, err
	}
	out := make([]connection.Inactive, 0, len(rows))
	for _, r := range rows {
		out = append(out, connection.Inactive{Guest: connection.Guest{Tenant: r.Tenant, App: r.App, User: r.Visitor}, ID: r.ID, Activity: r.LastActiveAt.Time})
	}
	return out, nil
}

// Recheck both owner and activity while locking. Skip a busy row rather
// than competing with an in-flight sign-in, grant rotation or invocation.
func (s *Store) ExpireGuest(ctx context.Context, c connection.Inactive, before time.Time) (connection.Record, error) {
	row, err := sqlc.New(s.Pool).ExpireGuestConnection(ctx, sqlc.ExpireGuestConnectionParams{
		Tenant: c.Tenant, App: c.App, Visitor: c.User, Connection: c.ID, Cutoff: pgtype.Timestamp{Time: before.UTC(), Valid: true}})
	if errors.Is(err, pgx.ErrNoRows) {
		return connection.Record{}, nil
	}
	if err != nil {
		return connection.Record{}, err
	}
	return guestRecord(row), nil
}
