package repo

import (
	"context"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/commercial"
	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) DeleteSpace(ctx context.Context, a domain.SpaceSubject) error {
	return s.administer(ctx, a, commercial.SpaceDelete, true, func(q *sqlc.Queries, r sqlc.AdministerSpaceRow) error {
		if r.State == "deleted" {
			return nil
		}
		id := uuid.NewString()
		return queueSpaceDeletion(ctx, q, sqlc.StartSpaceDeletionParams{Tenant: a.Tenant, Control: a.Control, Command: id, Key: "delete:" + id, Version: r.ResourceVersion})
	})
}

// Called with the workspace locked. Keep credentials, the lifecycle
// transition and its durable delivery in one database transaction.
func queueSpaceDeletion(ctx context.Context, q *sqlc.Queries, p sqlc.StartSpaceDeletionParams) error {
	pending, err := q.SpaceDeletionPending(ctx, sqlc.SpaceDeletionPendingParams{Tenant: p.Tenant, Control: p.Control})
	if err != nil || pending {
		return err
	}
	n, err := q.StartSpaceDeletion(ctx, p)
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrProductConflict
	}
	return detachSpaceKeys(ctx, q, p.Tenant, p.Control)
}

func detachSpaceKeys(ctx context.Context, q *sqlc.Queries, tenant, control string) error {
	if err := q.RevokeSpaceOnlyKeys(ctx, sqlc.RevokeSpaceOnlyKeysParams{Tenant: tenant, Control: control}); err != nil {
		return err
	}
	return q.DetachSpaceFromKeys(ctx, sqlc.DetachSpaceFromKeysParams{Tenant: tenant, Control: control})
}
