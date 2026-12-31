package repo

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

var errDeploymentKey = errors.New("deployment credential key initialization failed")

func deploymentIdentity(ctx context.Context, q *sqlc.Queries) (sqlc.DeploymentKeyIdentityRow, error) {
	rows, err := q.DeploymentKeyIdentity(ctx)
	if err != nil {
		return sqlc.DeploymentKeyIdentityRow{}, err
	}
	if len(rows) != 1 {
		return sqlc.DeploymentKeyIdentityRow{}, errDeploymentKey
	}
	id, err := uuid.Parse(rows[0].InstanceID)
	if err != nil || id.String() != rows[0].InstanceID {
		return sqlc.DeploymentKeyIdentityRow{}, errDeploymentKey
	}
	return rows[0], nil
}

// ProvisionDeploymentKey uses the shared Python/Go initialization lease.
// Object I/O happens outside the database transaction. Re-check the single
// setup row and its immutable reference while holding the installation lock.
func (s *Store) ProvisionDeploymentKey(ctx context.Context, sessions *Sessions) error {
	q := sqlc.New(s.pool)
	initial, err := deploymentIdentity(ctx, q)
	if err != nil {
		return err
	}
	const ttl = 120 * time.Second
	return sessions.withLease(ctx, "deployment-credentials:initialize:"+initial.InstanceID, ttl, ttl, func(ctx context.Context, verify func(context.Context) error) error {
		current, err := deploymentIdentity(ctx, q)
		if err != nil || current.InstanceID != initial.InstanceID {
			return errDeploymentKey
		}
		if err = verify(ctx); err != nil {
			return err
		}
		public, err := s.Keys.ProvisionDeployment(ctx, current.InstanceID, current.DeploymentCredentialKeyRef)
		if err != nil {
			return errDeploymentKey
		}
		return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			write := sqlc.New(tx)
			if err := write.LockSetup(ctx); err != nil {
				return err
			}
			if err := verify(ctx); err != nil {
				return err
			}
			if err := write.BindDeploymentKey(ctx, sqlc.BindDeploymentKeyParams{InstanceID: current.InstanceID, Reference: public}); err != nil {
				return err
			}
			bound, err := deploymentIdentity(ctx, write)
			if err != nil || bound.InstanceID != current.InstanceID || bound.DeploymentCredentialKeyRef == nil || *bound.DeploymentCredentialKeyRef != public {
				return errDeploymentKey
			}
			return nil
		})
	})
}
