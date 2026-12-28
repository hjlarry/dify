package repo

import (
	"context"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// DebitFree caps at the remaining provider balance under a row lock. Report
// exhaustion only after the partial debit has actually committed.
func (s *Store) DebitFree(ctx context.Context, tenant, row, request string, tokens int64) error {
	if tokens < 0 {
		return commercial.ErrInvalidQuota
	}
	var short bool
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		b, err := q.LockFreeProvider(ctx, sqlc.LockFreeProviderParams{Tenant: tenant, ProviderID: row})
		if err != nil {
			return err
		}
		if b.Capacity < 0 {
			return nil
		}
		charge := min(tokens, max(0, b.Capacity-b.Used))
		n, err := q.RecordFreeDebit(ctx, sqlc.RecordFreeDebitParams{Tenant: tenant, ProviderID: row, RequestID: request, Tokens: tokens, Charged: charge})
		if err != nil {
			return err
		}
		if n == 0 {
			prev, err := q.FreeDebit(ctx, sqlc.FreeDebitParams{Tenant: tenant, RequestID: request})
			if err != nil {
				return err
			}
			if prev.ProviderID != row || prev.Tokens != tokens {
				return commercial.ErrSettlementConflict
			}
			short = prev.Charged < tokens
			return nil
		}
		short = charge < tokens
		if charge == 0 {
			return nil
		}
		n, err = q.ApplyFreeDebit(ctx, sqlc.ApplyFreeDebitParams{Tenant: tenant, ProviderID: row, Amount: charge})
		if err == nil && n != 1 {
			return commercial.ErrSettlementConflict
		}
		return err
	})
	if err == nil && short {
		return commercial.ErrQuotaExceeded
	}
	return err
}
