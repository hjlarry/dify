package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// Keep registration and deletion requests serialized for the whole workspace.
// Only the lifecycle worker contacts KnowledgeFS.
func (s *Store) RequestWorkspaceCleanup(ctx context.Context, tenant string) ([]string, []string, error) {
	ids, commands := []string{}, []string{}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockRepairWorkspace(ctx, tenant); err != nil {
			return err
		}
		rows, err := q.LockManagedSpaces(ctx, tenant)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.State == "deleted" {
				continue
			}
			command, err := requestWorkspaceDeletion(ctx, q, tenant, row)
			if err != nil {
				return err
			}
			ids = append(ids, row.Control)
			commands = append(commands, command)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return ids, commands, nil
}

func requestWorkspaceDeletion(ctx context.Context, q *sqlc.Queries, tenant string, row sqlc.LockManagedSpacesRow) (string, error) {
	key := "workspace-cleanup:" + tenant + ":" + row.Control
	command := uuid.NewSHA1(uuid.NameSpaceURL, []byte("dify-kfs-"+key)).String()
	prior, err := q.FindDeletionRequest(ctx, sqlc.FindDeletionRequestParams{Tenant: tenant, Command: command, Control: row.Control})
	if errors.Is(err, pgx.ErrNoRows) {
		return command, queueSpaceDeletion(ctx, q, sqlc.StartSpaceDeletionParams{Tenant: tenant, Control: row.Control, Command: command, Key: key, Version: row.ResourceVersion})
	}
	if err != nil {
		return "", err
	}
	if prior.Command != command {
		return prior.Command, nil
	}
	if prior.Control != row.Control || prior.IdempotencyKey != key || prior.Operation != "delete" {
		return "", errors.New("workspace cleanup operation already has a different intent")
	}
	if prior.Status == "dead_letter" {
		if err := lifecycleChanged(q.RestoreDeletionCommand(ctx, sqlc.RestoreDeletionCommandParams{Tenant: tenant, Control: row.Control, Command: command})); err != nil {
			return "", err
		}
	}
	return command, nil
}

func (s *Store) FinalizeWorkspaceCleanup(ctx context.Context, tenant string, apply bool) (int64, error) {
	var n int64
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockRepairWorkspace(ctx, tenant); err != nil {
			return err
		}
		rows, err := q.LockManagedSpaces(ctx, tenant)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.State != "deleted" {
				return fmt.Errorf("workspace deletion blocked by control space %s in state %s", row.Control, row.State)
			}
		}
		if !apply {
			return nil
		}
		// Older terminal rows may still have key bindings. A cascading
		// deletion must not turn the last restriction into unrestricted access.
		for _, row := range rows {
			if err := detachSpaceKeys(ctx, q, tenant, row.Control); err != nil {
				return err
			}
		}
		for _, purge := range []func(context.Context, string) error{
			q.PurgeSpaceOperations, q.PurgeSpaceAudits, q.PurgeSpaceReservations, q.PurgeSpaceRevisions,
			q.PurgeAppSpaces, q.PurgeSpaceCredentials, q.PurgeSpacePolicies, q.PurgeSpacePermissions,
		} {
			if err := purge(ctx, tenant); err != nil {
				return err
			}
		}
		n, err = q.PurgeDeletedSpaces(ctx, tenant)
		if err == nil && n != int64(len(rows)) {
			return errors.New("control spaces changed during workspace cleanup")
		}
		return err
	})
	return n, err
}
