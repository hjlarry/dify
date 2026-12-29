package repo

import (
	"context"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) OAuthBearer(ctx context.Context, k domain.OAuthCredential) (domain.OAuthBearer, error) {
	var empty domain.OAuthBearer
	if s.pool == nil {
		return empty, domain.ErrUnavailable
	}
	q := sqlc.New(s.pool)
	row, err := q.FindOAuthBearer(ctx, &k.Digest)
	if err != nil {
		return empty, notFound(err, domain.ErrBearerInvalid)
	}
	if row.Expired {
		// A grant refresh rotates the hash in place. Never expire a new
		// credential that committed after our read.
		err = q.ExpireOAuthBearer(ctx, sqlc.ExpireOAuthBearerParams{Token: row.ID, Digest: &k.Digest})
		if err != nil {
			return empty, err
		}
		return empty, domain.ErrBearerInvalid
	}
	b := domain.OAuthBearer{
		Token: row.ID, Account: row.Account, Status: row.AccountStatus, Email: row.SubjectEmail, Issuer: row.Issuer, Client: row.ClientID,
		Grant: row.GrantID, Tenant: row.Tenant, Scope: row.Scope,
		CreatedAt: row.CreatedAt.Time, ExpiresAt: row.ExpiresAt.Time,
	}
	if !k.Accepts(b, row.Prefix, row.Resource) {
		return empty, domain.ErrBearerInvalid
	}
	if !row.NeedsTouch {
		return b, nil
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if b.Grant != "" {
			n, err := q.TouchOAuthGrant(ctx, sqlc.TouchOAuthGrantParams{GrantID: b.Grant, Account: b.Account})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrBearerInvalid
			}
		}
		n, err := q.TouchOAuthBearer(ctx, sqlc.TouchOAuthBearerParams{Token: b.Token, Digest: &k.Digest})
		if err != nil {
			return err
		}
		if n != 1 {
			return domain.ErrBearerInvalid
		}
		return nil
	})
	if err != nil {
		return empty, err
	}
	return b, nil
}
