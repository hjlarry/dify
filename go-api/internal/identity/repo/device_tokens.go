package repo

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func deviceReplacement(in domain.DeviceToken, current string) sqlc.ReplaceDeviceTokenParams {
	return sqlc.ReplaceDeviceTokenParams{
		ID: in.ID, Account: in.Account, Email: in.Email, Issuer: in.Issuer, Prefix: in.Prefix, Digest: in.Digest, CurrentID: current,
		Expires: mcpExpiry(in.Expires), Created: mcpExpiry(in.Created),
		LastUsed: pgtype.Timestamptz{Time: in.LastUsed, Valid: !in.LastUsed.IsZero()}, Revoked: pgtype.Timestamptz{Time: in.Revoked, Valid: !in.Revoked.IsZero()},
	}
}

func (s *Store) RotateDeviceToken(ctx context.Context, in domain.DeviceToken) (domain.DeviceRotation, error) {
	var rotation domain.DeviceRotation
	id, err := uuid.NewV7()
	if err != nil {
		return rotation, err
	}
	in.ID = id.String()
	in.Created = time.Now().UTC()
	in.Revoked, in.LastUsed = time.Time{}, time.Time{}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		row, err := q.LockDeviceToken(ctx, sqlc.LockDeviceTokenParams{Email: in.Email, Issuer: &in.Issuer, Client: in.Client, Label: in.Label})
		if errors.Is(err, pgx.ErrNoRows) {
			return q.InsertDeviceToken(ctx, sqlc.InsertDeviceTokenParams{ID: in.ID, Email: in.Email, Issuer: in.Issuer, Client: in.Client, Label: in.Label, Prefix: in.Prefix, Digest: in.Digest, Account: in.Account, Expires: mcpExpiry(in.Expires), Created: mcpExpiry(in.Created)})
		}
		if err != nil {
			return err
		}
		rotation.Previous = &domain.DeviceToken{ID: row.ID, Email: row.SubjectEmail, Issuer: row.Issuer, Account: row.Account, Client: in.Client, Label: in.Label, Prefix: row.Prefix, Digest: row.Digest, Expires: row.ExpiresAt.Time, Created: row.CreatedAt.Time, LastUsed: row.LastUsedAt.Time, Revoked: row.RevokedAt.Time}
		n, err := q.ReplaceDeviceToken(ctx, deviceReplacement(in, row.ID))
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrDeviceStateLost
		}
		return nil
	})
	if err != nil {
		return domain.DeviceRotation{}, err
	}
	rotation.ID, rotation.Digest = in.ID, in.Digest
	return rotation, nil
}

// Roll back only the version published by this approval. A concurrent
// replacement or revocation must win over a late Redis error.
func (s *Store) UndoDeviceToken(ctx context.Context, r domain.DeviceRotation) (bool, error) {
	q := sqlc.New(s.pool)
	if r.Previous == nil {
		n, err := q.UndoDeviceInsert(ctx, sqlc.UndoDeviceInsertParams{ID: r.ID, Digest: r.Digest})
		return n == 1, err
	}
	params := deviceReplacement(*r.Previous, r.ID)
	params.RollbackOnly, params.ExpectedHash = true, r.Digest
	n, err := q.ReplaceDeviceToken(ctx, params)
	return n == 1, err
}

func (s *Store) DeviceTokenLive(ctx context.Context, id, digest string) (bool, error) {
	if uuid.Validate(id) != nil || digest == "" {
		return false, nil
	}
	return sqlc.New(s.pool).DeviceTokenLive(ctx, sqlc.DeviceTokenLiveParams{ID: id, Digest: digest})
}

func (s *Store) ActiveDeviceEmail(ctx context.Context, email string) (bool, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return false, nil
	}
	return sqlc.New(s.pool).ActiveDeviceEmail(ctx, email)
}
