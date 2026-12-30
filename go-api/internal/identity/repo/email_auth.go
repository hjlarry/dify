package repo

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) EmailAccount(ctx context.Context, email string) (domain.EmailAccount, error) {
	row, err := sqlc.New(s.pool).EmailAccount(ctx, sqlc.EmailAccountParams{Email: email, Normalized: domain.NormalizedEmail(email)})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.EmailAccount{}, nil
	}
	return domain.EmailAccount{ID: row.ID, Name: row.Name, Email: row.Email, Status: row.Status, Language: row.Language}, err
}

func (s *Store) ResetAccountPassword(ctx context.Context, id, email, digest, salt string) error {
	n, err := sqlc.New(s.pool).ResetAccountPassword(ctx, sqlc.ResetAccountPasswordParams{Account: id, Email: email, Digest: digest, Salt: salt})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrAccountMissing
	}
	return nil
}

func (s *Store) AccountEmailByID(ctx context.Context, id string) (string, error) {
	email, err := sqlc.New(s.pool).AccountEmailByID(ctx, id)
	return email, notFound(err, domain.ErrAccountMissing)
}
