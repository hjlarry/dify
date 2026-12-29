package repo

import (
	"context"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) RequireComposerWorkflow(ctx context.Context, sc domain.Scope) error {
	_, err := sqlc.New(s.Pool).ComposerWorkflowApp(ctx, sqlc.ComposerWorkflowAppParams{Tenant: sc.Tenant, App: sc.App})
	return missing(err, domain.ErrMissing)
}

func (s *Store) WorkflowAgentImpact(ctx context.Context, sc domain.Scope, snapshot string) (domain.View, error) {
	if err := s.RequireComposerWorkflow(ctx, sc); err != nil {
		return nil, err
	}
	return snapshotImpact(ctx, sqlc.New(s.Pool), sc.Tenant, snapshot)
}

func snapshotImpact(ctx context.Context, q *sqlc.Queries, tenant, snapshot string) (domain.View, error) {
	bindings := []domain.View{}
	var id any
	if snapshot != "" {
		if uuid.Validate(snapshot) != nil {
			return nil, domain.ErrInvalid
		}
		rows, err := q.ComposerSnapshotImpact(ctx, sqlc.ComposerSnapshotImpactParams{Tenant: tenant, Snapshot: snapshot})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			bindings = append(bindings, domain.View{"app_id": row.App, "workflow_id": row.Workflow, "node_id": row.NodeID})
		}
		id = snapshot
	}
	return domain.View{"current_snapshot_id": id, "workflow_node_count": len(bindings), "bindings": bindings}, nil
}
