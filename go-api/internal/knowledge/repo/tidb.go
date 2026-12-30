package repo

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/db"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) TiDBEndpoint(ctx context.Context, tenant string, allocate bool) (domain.VectorEndpoint, error) {
	b, err := s.TiDBBinding(ctx, tenant, allocate)
	if err != nil {
		return domain.VectorEndpoint{}, err
	}
	return domain.VectorEndpoint{URL: b.Endpoint, Key: b.Account + ":" + b.Password}, nil
}

// Workspace ownership is durable. Only the call that inserted the reservation
// may create a cluster. A timeout without an ID must never trigger another POST.
func (s *Store) TiDBBinding(ctx context.Context, tenant string, allocate bool) (domain.TiDBBinding, error) {
	var empty domain.TiDBBinding
	q := sqlc.New(s.Pool)
	rows, err := q.WorkspaceTiDB(ctx, tenant)
	if err != nil {
		return empty, err
	}
	if len(rows) == 0 && allocate {
		if err = s.claimTiDB(ctx, tenant); err != nil {
			return empty, err
		}
		rows, err = q.WorkspaceTiDB(ctx, tenant)
		if err != nil {
			return empty, err
		}
	}
	if len(rows) != 1 || !rows[0].Active {
		return empty, domain.ErrVectorRoute
	}
	row := rows[0]
	if row.Status == "CREATING" {
		if row.ClusterID == "" || s.Clusters == nil {
			return empty, domain.ErrVectorPending
		}
		account, endpoint, err := s.Clusters.Ready(ctx, row.ClusterID)
		if err != nil {
			return empty, err
		}
		n, err := q.ActivateTiDB(ctx, sqlc.ActivateTiDBParams{Tenant: tenant, ID: row.ID, Cluster: row.ClusterID, Account: account, Endpoint: endpoint})
		if err != nil {
			return empty, err
		}
		if n != 1 {
			return empty, domain.ErrVectorPending
		}
		rows, err = q.WorkspaceTiDB(ctx, tenant)
		if err != nil || len(rows) != 1 || rows[0].ID != row.ID || !rows[0].Active {
			return empty, domain.ErrVectorRoute
		}
		row = rows[0]
	}
	if row.Status != "ACTIVE" || row.Account == "" || row.Password == "" || row.Endpoint == "" && s.TiDBFallback == "" {
		return empty, domain.ErrVectorRoute
	}
	return domain.TiDBBinding{ClusterID: row.ClusterID, Endpoint: cmp.Or(row.Endpoint, s.TiDBFallback), Account: row.Account, Password: row.Password}, nil
}

func (s *Store) claimTiDB(ctx context.Context, tenant string) error {
	lease, err := db.TryLease(ctx, s.Cache, s.cacheKey("create_tidb_serverless_cluster_lock"), 90*time.Second)
	if err != nil {
		return err
	}
	if lease == nil {
		return domain.ErrVectorPending
	}
	defer lease.Release()
	var reservation sqlc.ReserveTiDBParams
	err = pgx.BeginFunc(lease.Context, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockKnowledgeWorkspace(lease.Context, tenant); err != nil {
			return missing(err, domain.ErrVectorRoute)
		}
		rows, err := q.WorkspaceTiDB(lease.Context, tenant)
		if err != nil || len(rows) > 0 {
			return err
		}
		_, err = q.ClaimTiDB(lease.Context, sqlc.ClaimTiDBParams{Tenant: tenant, Fallback: s.TiDBFallback != ""})
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if s.Clusters == nil {
			return domain.ErrVectorRoute
		}
		random := func() string { return strings.ReplaceAll(uuid.NewString(), "-", "")[:16] }
		reservation = sqlc.ReserveTiDBParams{Tenant: tenant, ID: uuid.NewString(), Name: random(), Password: random()}
		return q.ReserveTiDB(lease.Context, reservation)
	})
	if err != nil || reservation.ID == "" {
		return err
	}
	id, createErr := s.Clusters.Create(lease.Context, reservation.Name, reservation.Password)
	if createErr != nil {
		id = ""
	}
	save, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n, err := sqlc.New(s.Pool).RecordTiDBCreation(save, sqlc.RecordTiDBCreationParams{Tenant: tenant, ID: reservation.ID, Cluster: id})
	if err != nil || n != 1 || id == "" {
		return domain.ErrVectorRoute
	}
	return domain.ErrVectorPending
}

// A request dated at the upper skew boundary is admissible for two skew
// windows. The nonce key and expiry are shared with 1.21.1 during cutover.
func (s *Store) ClaimSpaceNonce(ctx context.Context, nonce string) error {
	if s.Cache == nil {
		return domain.ErrBindingAuthUnavailable
	}
	ok, err := s.Cache.SetNX(ctx, s.cacheKey("knowledge_fs:tidb_nonce:v1:"+nonce), "1", (2*domain.SpaceBindingSkew+1)*time.Second).Result()
	if err != nil {
		return domain.ErrBindingAuthUnavailable
	}
	if !ok {
		return domain.ErrSpaceSignature
	}
	return nil
}
