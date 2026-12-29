package repo

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) OAuthSessions(ctx context.Context, account string, page, limit int) ([]domain.OAuthSession, int, error) {
	var total int64
	sessions := []domain.OAuthSession{}
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		var err error
		total, err = q.CountOAuthSessions(ctx, account)
		if err != nil {
			return err
		}
		if page < 1 || limit < 1 || limit > 100 || int64(page-1) > total/int64(limit) {
			return nil
		}
		rows, err := q.ListOAuthSessions(ctx, sqlc.ListOAuthSessionsParams{Account: account, StartAt: int64(page-1) * int64(limit), PageSize: int32(limit)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			var last *time.Time
			if r.LastUsedAt.Valid {
				last = &r.LastUsedAt.Time
			}
			sessions = append(sessions, domain.OAuthSession{ID: r.ID, Prefix: r.Prefix, Client: r.ClientID, Device: r.DeviceLabel, CreatedAt: r.CreatedAt.Time, ExpiresAt: r.ExpiresAt.Time, LastUsedAt: last})
		}
		return nil
	})
	return sessions, int(total), err
}

// Grant refresh and revocation both lock the grant before the access
// token. A device login owns its row, a connection owns its entire chain.
func (s *Store) RevokeOAuthSession(ctx context.Context, account, token string) (string, error) {
	var digest string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		id, err := q.SessionGrantID(ctx, sqlc.SessionGrantIDParams{Token: token, Account: account})
		if err != nil {
			return notFound(err, domain.ErrOpenSession)
		}
		grant := sqlc.LockOAuthGrantParams{GrantID: id, Account: account}
		if id != "" {
			if _, err = q.LockOAuthGrant(ctx, grant); err != nil {
				return notFound(err, domain.ErrOpenSession)
			}
		}
		digest, err = q.LockOAuthSession(ctx, sqlc.LockOAuthSessionParams{Token: token, Account: account, GrantID: id})
		if err != nil {
			return notFound(err, domain.ErrOpenSession)
		}
		if id == "" {
			return q.RevokeOAuthDevice(ctx, sqlc.RevokeOAuthDeviceParams{Token: token, Account: account})
		}
		if err = q.RevokeOAuthGrant(ctx, sqlc.RevokeOAuthGrantParams(grant)); err != nil {
			return err
		}
		if err = q.RevokeOAuthGrantTokens(ctx, sqlc.RevokeOAuthGrantTokensParams(grant)); err != nil {
			return err
		}
		return q.DeleteGrantRefreshTokens(ctx, id)
	})
	if err != nil {
		return "", err
	}
	return digest, nil
}

func (s *Sessions) InvalidateOAuth(ctx context.Context, digest string) error {
	return s.client.Del(ctx, s.prefix+"auth:token:"+digest).Err()
}
