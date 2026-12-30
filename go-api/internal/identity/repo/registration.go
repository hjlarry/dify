package repo

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) RegisterAccount(ctx context.Context, in domain.Registration) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := sqlc.New(tx)
	normalized := domain.NormalizedEmail(in.Email)
	if err = q.LockNormalizedEmail(ctx, normalized); err != nil {
		return err
	}
	n, err := q.CreateRegisteredAccount(ctx, sqlc.CreateRegisteredAccountParams{
		Account: in.ID, Name: in.Name, Email: in.Email, Normalized: normalized, Digest: in.Digest, Salt: in.Salt,
		Language: in.Language, Zone: in.Zone, Status: in.Status, Ip: in.IP,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrNormalizedEmailInUse
	}
	if in.Workspace != nil {
		return s.commitOwnerWorkspace(ctx, tx, in.ID, *in.Workspace)
	}
	return commitRegistration(ctx, tx)
}

// A disconnected client cannot know whether PostgreSQL committed. A caller
// must keep its email proof claimed until the outcome can be reconciled.
func commitRegistration(ctx context.Context, tx pgx.Tx) error {
	err := tx.Commit(ctx)
	var rejected *pgconn.PgError
	if err == nil || errors.Is(err, pgx.ErrTxCommitRollback) || (errors.As(err, &rejected) && (strings.HasPrefix(rejected.Code, "23") || strings.HasPrefix(rejected.Code, "40"))) {
		return err
	}
	return errors.Join(domain.ErrCommitUncertain, err)
}

func (s *Store) commitOwnerWorkspace(ctx context.Context, tx pgx.Tx, owner string, in domain.OwnerWorkspace) (err error) {
	q := sqlc.New(tx)
	if in.Prepare != nil {
		if err := in.Prepare(ctx); err != nil {
			return err
		}
	}
	public, err := s.keys.Create(ctx, in.ID, false)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && !errors.Is(err, domain.ErrCommitUncertain) {
			if cleanup := s.keys.DiscardUncommitted(in.ID, public); cleanup != nil {
				err = errors.Join(err, cleanup)
			}
		}
	}()
	if err = q.CreateSetupTenant(ctx, sqlc.CreateSetupTenantParams{Tenant: in.ID, Name: in.Name, PublicKey: public}); err != nil {
		return err
	}
	if err = q.CreateOwnerMembership(ctx, sqlc.CreateOwnerMembershipParams{Tenant: in.ID, Account: owner}); err != nil {
		return err
	}
	if err = initializePluginUpgrades(ctx, q, in.ID); err != nil {
		return err
	}
	if err = q.MarkFirstWorkspace(ctx, sqlc.MarkFirstWorkspaceParams{Account: owner, Tenant: in.ID}); err != nil {
		return err
	}
	if in.BeforeCommit != nil {
		if err = in.BeforeCommit(ctx); err != nil {
			return err
		}
	}
	return commitRegistration(ctx, tx)
}

func initializePluginUpgrades(ctx context.Context, q *sqlc.Queries, tenant string) error {
	return q.CreateWorkspaceUpgradeDefaults(ctx, sqlc.CreateWorkspaceUpgradeDefaultsParams{Tenant: tenant, UpgradeTime: provider.DefaultUpgradeTime(tenant)})
}
