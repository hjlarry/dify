package repo

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain/control"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) ControlSpaceCounts(ctx context.Context, tenant string) (control.Counts, error) {
	counts := control.Counts{States: map[string]int64{}}
	rows, err := sqlc.New(s.Pool).ControlSpaceCounts(ctx, tenant)
	for _, r := range rows {
		counts.States[r.State] = r.Total
		counts.Total += r.Total
		counts.Irreversible += r.Irreversible
	}
	return counts, err
}

func (s *Store) RegisterControlSpace(ctx context.Context, r control.Registration) (string, bool, error) {
	var id string
	var replay bool
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockRepairWorkspace(ctx, r.Tenant); err != nil {
			return err
		}
		rows, err := q.FindManagementSpace(ctx, sqlc.FindManagementSpaceParams{Tenant: r.Tenant, Provision: r.Key, Remote: r.Space})
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			prior := rows[0]
			if len(rows) != 1 || prior.OwnerID != r.Owner || prior.ProvisioningKey != r.Key || prior.RemoteID != r.Space {
				return control.ErrRegistration
			}
			id, replay = prior.ID, true
			// Replay may repair a missing owner grant, never revive a revoked one.
			return q.EnsureManagementOwner(ctx, sqlc.EnsureManagementOwnerParams{Tenant: r.Tenant, Control: id, OwnerID: r.Owner})
		}
		id, err = q.RegisterManagementSpace(ctx, sqlc.RegisterManagementSpaceParams{Control: uuid.NewString(), Tenant: r.Tenant, Provision: r.Key, OwnerID: r.Owner, Remote: r.Space, Revision: r.Revision})
		if err != nil {
			return err
		}
		return q.InitializeSpaceGrants(ctx, sqlc.InitializeSpaceGrantsParams{Tenant: r.Tenant, Control: id, Actor: r.Owner, Accounts: []string{r.Owner}})
	})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return "", false, control.ErrRegistration
	}
	return id, replay, err
}

func (s *Store) RepairControlSpace(ctx context.Context, tenant, id, remote string, revision, version int64) error {
	n, err := sqlc.New(s.Pool).RepairManagementSpace(ctx, sqlc.RepairManagementSpaceParams{Tenant: tenant, Control: id, Remote: remote, Revision: revision, Version: version})
	if err != nil {
		return err
	}
	if n != 1 {
		return control.ErrRepair
	}
	return nil
}

func (s *Store) ManagementInventory(ctx context.Context, limit int) ([]control.InventoryEntry, error) {
	rows, err := sqlc.New(s.Pool).ManagementInventory(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	result := make([]control.InventoryEntry, len(rows))
	for i, r := range rows {
		result[i] = control.InventoryEntry(r)
	}
	return result, nil
}
