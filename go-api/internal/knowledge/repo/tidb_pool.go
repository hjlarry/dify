package repo

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Reserve the whole 1.21.1 batch before sending a billable request.
// Incomplete and failed reservations count toward the idle target until
// an operator has checked the provider's record of the original request.
func (s *Store) ReserveIdleTiDB(ctx context.Context, target int) ([]domain.IdleTiDB, error) {
	var batch []domain.IdleTiDB
	err := pgx.BeginTxFunc(ctx, s.Pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if err := q.LockTiDBReserve(ctx); err != nil {
			return err
		}
		n, err := q.CountIdleTiDB(ctx)
		if err != nil || n >= int64(target) {
			return err
		}
		for range domain.TiDBBatchSize {
			b := domain.IdleTiDB{ID: uuid.NewString(), Name: strings.ReplaceAll(uuid.NewString(), "-", ""), Password: strings.ReplaceAll(uuid.NewString(), "-", "")[:16]}
			if err := q.ReserveIdleTiDB(ctx, sqlc.ReserveIdleTiDBParams{ID: b.ID, Name: b.Name, Password: b.Password}); err != nil {
				return err
			}
			batch = append(batch, b)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return batch, nil
}

func (s *Store) RecordIdleTiDB(ctx context.Context, batch, created []domain.IdleTiDB) error {
	results := make(map[string]domain.IdleTiDB, len(created))
	for _, v := range created {
		results[v.ID] = v
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		for _, b := range batch {
			v, ok := results[b.ID]
			if ok && b.Name != v.Name {
				return domain.ErrVectorRoute
			}
			n, err := q.SetIdleTiDBCluster(ctx, sqlc.SetIdleTiDBClusterParams{ID: b.ID, Name: b.Name, Cluster: v.ClusterID, Endpoint: v.Endpoint})
			if err != nil {
				return err
			}
			if n != 1 {
				return domain.ErrVectorRoute
			}
		}
		return nil
	})
}

func (s *Store) PendingIdleTiDB(ctx context.Context, after string) ([]domain.IdleTiDB, error) {
	if after == "" {
		after = uuid.Nil.String()
	}
	rows, err := sqlc.New(s.Pool).PendingIdleTiDB(ctx, after)
	if err != nil {
		return nil, err
	}
	out := make([]domain.IdleTiDB, len(rows))
	for i, row := range rows {
		out[i] = domain.IdleTiDB{ID: row.ID, ClusterID: row.ClusterID, Endpoint: row.Endpoint}
	}
	return out, nil
}

func (s *Store) MarkIdleTiDB(ctx context.Context, updates []domain.IdleTiDB) error {
	if len(updates) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		for _, b := range updates {
			if b.Account == "" || b.ClusterID == "" {
				return domain.ErrVectorRoute
			}
			if err := q.SetIdleTiDBStatus(ctx, sqlc.SetIdleTiDBStatusParams{ID: b.ID, Cluster: b.ClusterID, Account: b.Account, Endpoint: b.Endpoint}); err != nil {
				return err
			}
		}
		return nil
	})
}
