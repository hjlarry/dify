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
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New(tx)
	normalized := domain.NormalizedEmail(in.Email)
	if err = q.LockNormalizedEmail(ctx, normalized); err != nil {
		return err
	}
	n, err := q.CreateRegisteredAccount(ctx, sqlc.CreateRegisteredAccountParams{
		Account: in.ID, Initialized: in.Initialized, Name: in.Name, Email: in.Email, Normalized: normalized, Digest: in.Digest, Salt: in.Salt,
		Language: in.Language, Zone: in.Zone, Status: in.Status, Ip: in.IP,
	})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrNormalizedEmailInUse
	}
	if in.Workspace != nil {
		_, err = s.commitWorkspace(ctx, tx, in.ID, *in.Workspace)
		return err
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

func (s *Store) ProvisioningOwner(ctx context.Context, email string) (string, error) {
	id, err := sqlc.New(s.pool).ProvisioningOwner(ctx, email)
	return id, notFound(err, domain.ErrAccountMissing)
}

func (s *Store) ProvisionWorkspace(ctx context.Context, owner string, in domain.OwnerWorkspace) (domain.ProvisionedWorkspace, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return domain.ProvisionedWorkspace{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if owner != "" {
		if _, err := sqlc.New(tx).LockAccount(ctx, owner); err != nil {
			return domain.ProvisionedWorkspace{}, notFound(err, domain.ErrAccountMissing)
		}
	}
	return s.commitWorkspace(ctx, tx, owner, in)
}

func (s *Store) commitWorkspace(ctx context.Context, tx pgx.Tx, owner string, in domain.OwnerWorkspace) (out domain.ProvisionedWorkspace, err error) {
	q := sqlc.New(tx)
	if in.Prepare != nil {
		if err = in.Prepare(ctx); err != nil {
			return out, err
		}
	}
	n, err := q.ReserveWorkspace(ctx, sqlc.ReserveWorkspaceParams{Tenant: in.ID, Name: in.Name})
	if err != nil {
		return out, err
	}
	if n != 1 {
		return out, domain.ErrWorkspaceIDConflict
	}
	public, err := s.Keys.Create(ctx, in.ID, false)
	if err != nil {
		return out, err
	}
	defer func() {
		if err != nil && !errors.Is(err, domain.ErrCommitUncertain) {
			if cleanup := s.Keys.DiscardUncommitted(in.ID, public); cleanup != nil {
				err = errors.Join(err, cleanup)
			}
		}
	}()
	row, err := q.BindWorkspacePublicKey(ctx, sqlc.BindWorkspacePublicKeyParams{Tenant: in.ID, PublicKey: public})
	if err != nil {
		return out, err
	}
	if owner != "" {
		if err = q.CreateOwnerMembership(ctx, sqlc.CreateOwnerMembershipParams{Tenant: in.ID, Account: owner}); err != nil {
			return out, err
		}
		if err = q.MarkFirstWorkspace(ctx, sqlc.MarkFirstWorkspaceParams{Account: owner, Tenant: in.ID}); err != nil {
			return out, err
		}
	}
	if err = s.initializeWorkspacePlugins(ctx, q, in.ID); err != nil {
		return out, err
	}
	if in.BeforeCommit != nil {
		if err = in.BeforeCommit(ctx); err != nil {
			return out, err
		}
	}
	if err = commitRegistration(ctx, tx); err != nil {
		return out, err
	}
	return domain.ProvisionedWorkspace{ID: in.ID, Name: in.Name, PublicKey: public, Plan: row.Plan, Status: row.Status, Created: row.CreatedAt.Time, Updated: row.UpdatedAt.Time}, nil
}

func (s *Store) initializeWorkspacePlugins(ctx context.Context, q *sqlc.Queries, tenant string) error {
	if err := q.CreateWorkspaceUpgradeDefaults(ctx, sqlc.CreateWorkspaceUpgradeDefaultsParams{Tenant: tenant, UpgradeTime: provider.DefaultUpgradeTime(tenant)}); err != nil {
		return err
	}
	if len(s.DefaultPluginIDs) == 0 {
		return nil
	}
	return q.EnqueuePluginDefaults(ctx, sqlc.EnqueuePluginDefaultsParams{Tenant: tenant, PluginIds: s.DefaultPluginIDs})
}

// Serialize activation with invitations and other tabs for this account.
// Existing normal memberships win even if creation is now disabled.
func (s *Store) ActivateWorkspace(ctx context.Context, account string, in domain.OwnerWorkspace) (domain.WorkspaceActivation, error) {
	var out domain.WorkspaceActivation
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := sqlc.New(tx)
	owner, err := q.LockActivationAccount(ctx, account)
	if err != nil {
		return out, notFound(err, domain.ErrAccountMissing)
	}
	status := owner.Status
	if in.LoginEmail != "" && in.LoginEmail != owner.Email {
		return out, domain.ErrEmailMismatch
	}
	if status != "active" && status != "uninitialized" && (status != "pending" || in.LoginEmail == "") {
		return out, domain.ErrSession
	}
	row, err := q.WorkspaceActivation(ctx, account)
	if err == nil {
		if status == "uninitialized" {
			if err = q.ActivateJoinedAccount(ctx, account); err != nil {
				return out, err
			}
			if err = commitRegistration(ctx, tx); err != nil {
				return out, err
			}
		}
	} else if errors.Is(err, pgx.ErrNoRows) {
		if _, err = s.commitWorkspace(ctx, tx, account, in); err != nil {
			return out, err
		}
		row, err = sqlc.New(s.pool).WorkspaceActivation(ctx, account)
		if err != nil {
			return out, notFound(err, domain.Reject(404, "not_found", "Workspace not found."))
		}
	} else {
		return out, err
	}
	return domain.WorkspaceActivation{ID: row.WorkspaceID, FirstCreated: timestamp(row.FirstWorkspaceCreatedAt)}, nil
}

func (s *Store) HasActiveWorkspace(ctx context.Context, id string) (bool, error) {
	_, err := sqlc.New(s.pool).WorkspaceActivation(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}
func (s *Store) CompleteCodeLogin(ctx context.Context, a domain.LoginAccount, ip string, initialize bool) error {
	n, err := sqlc.New(s.pool).CompleteCodeLogin(ctx, sqlc.CompleteCodeLoginParams{Account: a.ID, Email: a.Email, Ip: ip, Initialize: initialize})
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrAccountMissing
	}
	return nil
}
