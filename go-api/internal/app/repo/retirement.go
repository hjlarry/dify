package repo

import (
	"context"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

// The App lock is held by Remove. Ownership, retirement and the deletion
// itself must commit together, without calls to the external Agent runtime.
func retireAppAgents(ctx context.Context, q *sqlc.Queries, sc domain.Scope, mode string) error {
	rows, err := q.LockAppAgents(ctx, sqlc.LockAppAgentsParams{Tenant: sc.Tenant, App: sc.App, IsAgent: mode == "agent"})
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(rows))
	roster := ""
	for _, row := range rows {
		if row.Scope == "roster" {
			if roster != "" {
				return domain.ErrForbidden
			}
			roster = row.AgentID
		}
		ids = append(ids, row.AgentID)
	}
	if sc.Agent != roster {
		return domain.ErrMissing
	}
	if workflowApp(mode) {
		if err := q.DropAppWorkflowBindings(ctx, sqlc.DropAppWorkflowBindingsParams{Tenant: sc.Tenant, App: sc.App}); err != nil {
			return err
		}
	}
	if err := q.RetireAppWorkspaces(ctx, sqlc.RetireAppWorkspacesParams{Tenant: sc.Tenant, App: sc.App}); err != nil {
		return err
	}
	return archiveAgents(ctx, q, sc, ids)
}

// Keep a displaced node alive if any published workflow version still pins
// it. Lock only the inline Agents affected by this edit before checking owners.
func retireDisplaced(ctx context.Context, q *sqlc.Queries, sc domain.Scope, agents []string) error {
	if len(agents) == 0 {
		return nil
	}
	ids, err := q.LockDisplacedInlineAgents(ctx, sqlc.LockDisplacedInlineAgentsParams{Tenant: sc.Tenant, App: sc.App, Agents: agents})
	if err != nil {
		return err
	}
	return archiveAgents(ctx, q, sc, ids)
}

func archiveAgents(ctx context.Context, q *sqlc.Queries, sc domain.Scope, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	archived, err := q.ArchiveAppAgents(ctx, sqlc.ArchiveAppAgentsParams{Tenant: sc.Tenant, Account: sc.Account, Agents: ids})
	if err != nil || len(archived) == 0 {
		return err
	}
	ids = ids[:0]
	var backing []string
	for _, row := range archived {
		ids = append(ids, row.AgentID)
		if row.Scope == "workflow_only" && row.BackingApp != "" && row.BackingApp != sc.App {
			backing = append(backing, row.BackingApp)
		}
	}
	if err := q.ReleaseArchivedAgentBindings(ctx, sqlc.ReleaseArchivedAgentBindingsParams{Tenant: sc.Tenant, Agents: ids}); err != nil {
		return err
	}
	if err := q.LockAgentWorkspaces(ctx, sqlc.LockAgentWorkspacesParams{Tenant: sc.Tenant, Agents: ids}); err != nil {
		return err
	}
	spaces, err := q.ReleaseAgentWorkspaceBindings(ctx, sqlc.ReleaseAgentWorkspaceBindingsParams{Tenant: sc.Tenant, Agents: ids})
	if err != nil {
		return err
	}
	if len(spaces) > 0 {
		if err := q.RetireEmptyAgentWorkspaces(ctx, sqlc.RetireEmptyAgentWorkspacesParams{Tenant: sc.Tenant, Workspaces: spaces}); err != nil {
			return err
		}
	}
	slices.Sort(backing)
	for _, app := range slices.Compact(backing) {
		_, err := q.LockUnownedBackingApp(ctx, sqlc.LockUnownedBackingAppParams{Tenant: sc.Tenant, App: app})
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if err := q.RetireAppWorkspaces(ctx, sqlc.RetireAppWorkspacesParams{Tenant: sc.Tenant, App: app}); err != nil {
			return err
		}
		if err := deleteAndEnqueue(ctx, q, sc.Tenant, app); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) PurgeArchivedAgents(ctx context.Context) (int64, error) {
	return sqlc.New(s.Pool).PurgeArchivedAgents(ctx)
}

// RetireWorkspaceAgents also covers archived Agents, detached bindings
// and homes whose original application no longer exists. The collection
// worker owns remote removal and only then releases the database records.
func (s *Store) RetireWorkspaceAgents(ctx context.Context, tenant string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		if _, err := q.LockCleanupWorkspace(ctx, tenant); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := q.LockCleanupAgents(ctx, tenant); err != nil {
			return err
		}
		apps, err := q.OrphanedBackingApps(ctx, tenant)
		if err != nil {
			return err
		}
		if err = q.ArchiveWorkspaceAgents(ctx, tenant); err != nil {
			return err
		}
		if err = q.RetireWorkspaceResources(ctx, tenant); err != nil {
			return err
		}
		for _, id := range apps {
			if err = q.StageAppDeletion(ctx, sqlc.StageAppDeletionParams{Tenant: tenant, App: id}); err != nil {
				return err
			}
		}
		return nil
	})
}
