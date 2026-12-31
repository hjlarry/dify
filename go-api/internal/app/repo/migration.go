package repo

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
)

func (s *Store) MigrationWorkspaces(ctx context.Context, filter migration.Workspace) ([]migration.Tenant, error) {
	if filter.ID != "" && uuid.Validate(filter.ID) != nil {
		return nil, fmt.Errorf("invalid workspace id %q", filter.ID)
	}
	rows, err := sqlc.New(s.Pool).MigrationWorkspaces(ctx, sqlc.MigrationWorkspacesParams{WorkspaceID: filter.ID, WorkspaceName: filter.Name})
	if err != nil {
		return nil, err
	}
	result := make([]migration.Tenant, len(rows))
	for i, r := range rows {
		result[i] = migration.Tenant{Workspace: migration.Workspace{ID: r.ID, Name: r.Name}, Owner: r.OwnerID}
	}
	return result, nil
}

func (s *Store) MigrationApps(ctx context.Context, tenant string, selection migration.Apps) ([]migration.App, error) {
	params := sqlc.MigrationAppsParams{Tenant: tenant, AllApps: selection.All}
	if !selection.All {
		for _, id := range selection.IDs {
			if uuid.Validate(id) != nil {
				return nil, fmt.Errorf("invalid app id %q", id)
			}
		}
		params.AppIds = selection.IDs
	}
	rows, err := sqlc.New(s.Pool).MigrationApps(ctx, params)
	if err != nil {
		return nil, err
	}
	apps := make([]migration.App, len(rows))
	found := make(map[string]bool, len(rows))
	for i, r := range rows {
		apps[i] = migration.App{ID: r.ID, Name: r.Name, Mode: r.Mode}
		found[r.ID] = true
	}
	if !selection.All {
		for _, id := range selection.IDs {
			if !found[id] {
				return nil, fmt.Errorf("app %s missing in workspace or unsupported mode", id)
			}
		}
	}
	return apps, nil
}

func (s *Store) MigrationToolOptions(ctx context.Context, tenant string) ([]migration.ToolOption, error) {
	rows, err := sqlc.New(s.Pool).MigrationToolOptions(ctx, tenant)
	if err != nil {
		return nil, err
	}
	options := make([]migration.ToolOption, len(rows))
	for i, r := range rows {
		options[i] = migration.ToolOption(r)
	}
	return options, nil
}
