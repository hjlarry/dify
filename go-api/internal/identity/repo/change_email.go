package repo

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) Integrations(ctx context.Context, id string) (map[string]int64, error) {
	rows, err := sqlc.New(s.pool).AccountIntegrations(ctx, id)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Provider] = r.CreatedAt.Time.Unix()
	}
	return out, nil
}

func (s *Store) EmailInUse(ctx context.Context, account, email string) (bool, error) {
	return sqlc.New(s.pool).AccountEmailInUse(ctx, sqlc.AccountEmailInUseParams{Account: account, Email: email, Normalized: domain.NormalizedEmail(email)})
}

func (s *Store) ResetEmail(ctx context.Context, account, expected, email string) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		normalized := domain.NormalizedEmail(email)
		if err := q.LockNormalizedEmail(ctx, normalized); err != nil {
			return err
		}
		a, err := q.LockActivationAccount(ctx, account)
		if err != nil {
			return notFound(err, domain.ErrAccountMissing)
		}
		if a.Status != "active" || !strings.EqualFold(a.Email, expected) {
			return domain.ErrAccountMissing
		}
		used, err := q.AccountEmailInUse(ctx, sqlc.AccountEmailInUseParams{Account: account, Email: email, Normalized: normalized})
		if err != nil {
			return err
		}
		if used {
			return domain.ErrEmailInUse
		}
		if err = q.ChangeAccountEmail(ctx, sqlc.ChangeAccountEmailParams{Account: account, Email: email, Normalized: normalized}); err != nil {
			return err
		}
		return q.UnbindAccountIntegrations(ctx, account)
	})
}
