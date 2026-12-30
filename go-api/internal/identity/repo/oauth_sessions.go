package repo

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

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
func (s *Store) RevokeOAuthSession(ctx context.Context, account, token string) ([]string, error) {
	var digests []string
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
		digest, err := q.LockOAuthSession(ctx, sqlc.LockOAuthSessionParams{Token: token, Account: account, GrantID: id})
		if err != nil {
			return notFound(err, domain.ErrOpenSession)
		}
		if id == "" {
			if digest != "" {
				digests = []string{digest}
			}
			return q.RevokeOAuthDevice(ctx, sqlc.RevokeOAuthDeviceParams{Token: token, Account: account})
		}

		digests, err = revokeGrant(ctx, q, grant)
		return err
	})
	if err != nil {
		return nil, err
	}
	return digests, nil
}

// Caller holds the grant row lock. Collect every cached bearer before
// clearing the digests, and return them only after the transaction commits.
func revokeGrant(ctx context.Context, q *sqlc.Queries, grant sqlc.LockOAuthGrantParams) ([]string, error) {
	hashes, err := q.OAuthGrantDigests(ctx, grant.GrantID)
	if err != nil {
		return nil, err
	}
	if err = q.RevokeOAuthGrant(ctx, sqlc.RevokeOAuthGrantParams(grant)); err != nil {
		return nil, err
	}
	if err = q.RevokeOAuthGrantTokens(ctx, sqlc.RevokeOAuthGrantTokensParams(grant)); err != nil {
		return nil, err
	}
	return hashes, q.DeleteGrantRefreshTokens(ctx, grant.GrantID)
}

func (s *Sessions) InvalidateOAuth(ctx context.Context, digests ...string) error {
	keys := make([]string, 0, len(digests))
	for _, digest := range digests {
		if digest != "" {
			keys = append(keys, s.prefix+"auth:token:"+digest)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return s.client.Del(ctx, keys...).Err()
}

func (s *Store) MCPConnections(ctx context.Context, account string, resources []string) ([]domain.MCPConnection, error) {
	rows, err := sqlc.New(s.pool).MCPConnections(ctx, sqlc.MCPConnectionsParams{Account: account, Resources: resources})
	if err != nil {
		return nil, err
	}
	out := make([]domain.MCPConnection, 0, len(rows))
	for _, row := range rows {
		grant := domain.MCPConnection{ID: row.ID, Name: row.Name, Workspace: row.Workspace, Scopes: strings.Fields(row.Scope), CreatedAt: row.CreatedAt.Time}
		if row.ExpiresAt.Valid {
			grant.ExpiresAt = &row.ExpiresAt.Time
		}
		if row.LastUsedAt.Valid {
			grant.LastUsedAt = &row.LastUsedAt.Time
		}
		out = append(out, grant)
	}
	return out, nil
}

func (s *Store) RevokeMCPConnection(ctx context.Context, account, grant string, resources []string) ([]string, error) {
	var hashes []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		id, err := q.LockMCPConnection(ctx, sqlc.LockMCPConnectionParams{Account: account, GrantID: grant, Resources: resources})
		if err != nil {
			return notFound(err, domain.ErrMCPConnection)
		}
		hashes, err = revokeGrant(ctx, q, sqlc.LockOAuthGrantParams{Account: account, GrantID: id})
		return err
	})
	if err != nil {
		return nil, err
	}
	return hashes, nil
}

func (s *Store) PruneOAuthSessions(ctx context.Context, cutoff time.Time) error {
	q := sqlc.New(s.pool)
	for {
		n, err := q.DeleteExpiredOAuthSessions(ctx, pgtype.Timestamptz{Time: cutoff.UTC(), Valid: true})
		if err != nil || n == 0 {
			return err
		}
	}
}
