package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) SpaceRepairs(ctx context.Context, batch int) ([]domain.SpaceRepair, error) {
	rows, err := sqlc.New(s.Pool).FindSpaceRepairs(ctx, int32(batch))
	if err != nil {
		return nil, err
	}
	items := make([]domain.SpaceRepair, len(rows))
	for i, r := range rows {
		items[i] = domain.SpaceRepair{Tenant: r.Tenant, Control: r.Control, ProvisioningKey: r.ProvisioningKey, State: r.State, OperationID: r.OperationID, Version: r.ResourceVersion}
	}
	return items, nil
}

func (s *Store) RepairSpace(ctx context.Context, r domain.SpaceRepair, remote domain.RemoteSpace) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockRepairWorkspace(ctx, r.Tenant); err != nil {
			return err
		}
		_, err := q.LockSpaceRepair(ctx, sqlc.LockSpaceRepairParams{Tenant: r.Tenant, Control: r.Control, Command: r.OperationID, Version: r.Version, Provision: r.ProvisioningKey, State: r.State})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		switch r.State {
		case "provisioning":
			c := domain.LifecycleCommand{LifecycleBinding: domain.LifecycleBinding{Tenant: r.Tenant, Control: r.Control, OperationID: r.OperationID}, Target: domain.LifecycleTarget{ProvisioningKey: r.ProvisioningKey}}
			return bindLifecycleSpace(ctx, q, c, remote, "provisioning", "active")
		case "deleting":
			restored, err := q.RestoreDeletionCommand(ctx, sqlc.RestoreDeletionCommandParams{Tenant: r.Tenant, Control: r.Control, Command: r.OperationID})
			if err != nil || restored == 1 {
				return err
			}
			id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(fmt.Sprintf("dify-kfs-orphan-cleanup:%s:%s:%d", r.Tenant, r.Control, r.Version)))
			return queueSpaceDeletion(ctx, q, sqlc.StartSpaceDeletionParams{Tenant: r.Tenant, Control: r.Control, Version: r.Version, Command: id.String(), Key: "orphan-cleanup:" + r.Tenant + ":" + r.Control})
		}
		return domain.ErrLifecycleLease
	})
}
