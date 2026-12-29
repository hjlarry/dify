package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// ReserveTransfer serializes eviction and insertion for a single owner.
// Storage cleanup can follow the transaction since retired IDs are already
// inaccessible, including to other processes with a valid link.
func (s *Store) ReserveTransfer(ctx context.Context, t domain.Transfer, ttl, retain int32) (domain.Transfer, []string, error) {
	var expired []string
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockTransferOwner(ctx, t.Owner); err != nil {
			return err
		}
		var err error
		expired, err = q.RetireFileTransfers(ctx, sqlc.RetireFileTransfersParams{OwnerID: t.Owner, Retain: retain})
		if err != nil {
			return err
		}
		times, err := q.ReserveFileTransfer(ctx, sqlc.ReserveFileTransferParams{TransferID: t.ID, OwnerID: t.Owner, TokenDigest: t.TokenDigest, Folder: t.Folder, Direction: t.Direction, Ttl: ttl})
		t.Created, t.Expires = times.CreatedAt.Time, times.ExpiresAt.Time
		return err
	})
	if err != nil {
		return domain.Transfer{}, nil, err
	}
	return t, expired, nil
}

func (s *Store) LiveTransfer(ctx context.Context, id string) (domain.Transfer, error) {
	if uuid.Validate(id) != nil {
		return domain.Transfer{}, domain.ErrTransferGone
	}
	row, err := sqlc.New(s.Pool).LiveFileTransfer(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Transfer{}, domain.ErrTransferGone
	}
	if err != nil {
		return domain.Transfer{}, err
	}
	return domain.Transfer{ID: row.TransferID, Owner: row.OwnerID, TokenDigest: row.TokenDigest, Direction: row.Direction, Folder: row.Folder,
		Created: row.CreatedAt.Time, Expires: row.ExpiresAt.Time, Received: row.ReceivedAt.Time, Name: row.FileName, Media: row.Media, Size: row.FileSize, Digest: row.Digest}, nil
}

func (s *Store) ClaimTransfer(ctx context.Context, t domain.Transfer) (bool, error) {
	n, err := sqlc.New(s.Pool).ClaimFileTransfer(ctx, sqlc.ClaimFileTransferParams{TransferID: t.ID, TokenDigest: t.TokenDigest, FileName: t.Name, Media: t.Media, FileSize: t.Size, Digest: t.Digest})
	return n == 1, err
}

func (s *Store) ReleaseTransfer(ctx context.Context, t domain.Transfer) error {
	return sqlc.New(s.Pool).ReleaseFileTransfer(ctx, sqlc.ReleaseFileTransferParams{TransferID: t.ID, TokenDigest: t.TokenDigest, Digest: t.Digest})
}

func (s *Store) ExpiredTransfers(ctx context.Context, limit int32) ([]string, error) {
	return sqlc.New(s.Pool).ExpiredFileTransfers(ctx, limit)
}

func (s *Store) DeleteTransfer(ctx context.Context, id string) error {
	return sqlc.New(s.Pool).DeleteExpiredFileTransfer(ctx, id)
}

func (s *Store) ExistingTransfers(ctx context.Context, ids []string) ([]string, error) {
	return sqlc.New(s.Pool).ExistingFileTransfers(ctx, ids)
}
