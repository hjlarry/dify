package repo

import (
	"context"
	"errors"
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
	return sqlc.New(s.pool).AccountEmailInUse(ctx, sqlc.AccountEmailInUseParams{Account: account, Email: email, Normalized: domain.NormalizedEmail(email), RejectSame: true})
}

func (s *Store) OperatorAccount(ctx context.Context, email string) (domain.EmailAccount, error) {
	rows, err := sqlc.New(s.pool).OperatorAccounts(ctx, sqlc.OperatorAccountsParams{Email: email, Normalized: domain.NormalizedEmail(email)})
	if err != nil {
		return domain.EmailAccount{}, err
	}
	if len(rows) == 0 {
		return domain.EmailAccount{}, domain.ErrAccountMissing
	}
	if len(rows) == 2 && rows[0].Email == email && rows[1].Email == email {
		return domain.EmailAccount{}, errors.New("multiple accounts have this email")
	}
	return domain.EmailAccount{ID: rows[0].ID, Email: rows[0].Email}, nil
}

func (s *Store) ResetEmail(ctx context.Context, account, expected, email string) error {
	return s.changeEmail(ctx, account, expected, email, true)
}

// SetOperatorEmail keeps the account's linked providers and status intact.
func (s *Store) SetOperatorEmail(ctx context.Context, a domain.EmailAccount, email string) error {
	return s.changeEmail(ctx, a.ID, a.Email, email, false)
}

func (s *Store) changeEmail(ctx context.Context, account, expected, email string, selfService bool) error {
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
		if selfService {
			if a.Status != "active" || !strings.EqualFold(a.Email, expected) {
				return domain.ErrAccountMissing
			}
		} else if a.Email != expected {
			return domain.ErrAccountMissing
		}
		used, err := q.AccountEmailInUse(ctx, sqlc.AccountEmailInUseParams{Account: account, Email: email, Normalized: normalized, RejectSame: selfService})
		if err != nil {
			return err
		}
		if used {
			return domain.ErrEmailInUse
		}
		if err = q.ChangeAccountEmail(ctx, sqlc.ChangeAccountEmailParams{Account: account, Email: email, Normalized: normalized}); err != nil {
			return err
		}
		if selfService {
			return q.UnbindAccountIntegrations(ctx, account)
		}
		return nil
	})
}
