package repo

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/langgenius/dify/go-api/internal/app/domain"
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

func (s *Store) MigrationOperator(ctx context.Context, tenant, email string) (migration.Operator, error) {
	r, err := sqlc.New(s.Pool).MigrationOperator(ctx, sqlc.MigrationOperatorParams{Tenant: tenant, Email: email})
	if errors.Is(err, pgx.ErrNoRows) {
		return migration.Operator{}, errors.New("no matching operator account in target workspace")
	}
	return migration.Operator(r), err
}

func (s *Store) MigrationAppExists(ctx context.Context, tenant, app string) (bool, error) {
	return sqlc.New(s.Pool).MigrationAppExists(ctx, sqlc.MigrationAppExistsParams{Tenant: tenant, App: app})
}

func (s *Store) MigrationWorkflowPublished(ctx context.Context, tenant, app string) (bool, error) {
	if uuid.Validate(app) != nil {
		return false, domain.ErrMissing
	}
	published, err := sqlc.New(s.Pool).MigrationWorkflowPublished(ctx, sqlc.MigrationWorkflowPublishedParams{Tenant: tenant, App: app})
	return published, missing(err, domain.ErrMissing)
}

// A name, source ID and backing workflow can each be reused independently on
// the destination. Do not choose an arbitrary row to overwrite on a split match.
func migrationMatch(ids []string, err error) (string, error) {
	if err != nil || len(ids) == 0 {
		return "", err
	}
	if len(ids) > 1 {
		return "", errors.New("different destination providers match the same migration tool")
	}
	return ids[0], nil
}

func (s *Store) MigrationWorkflowToolID(ctx context.Context, tenant, app, name, id string) (string, error) {
	return migrationMatch(sqlc.New(s.Pool).MigrationWorkflowToolIDs(ctx, sqlc.MigrationWorkflowToolIDsParams{Tenant: tenant, App: app, Name: name, Tool: id}))
}

func (s *Store) MigrationMCPID(ctx context.Context, tenant, server, id string) (string, error) {
	return migrationMatch(sqlc.New(s.Pool).MigrationMCPIDs(ctx, sqlc.MigrationMCPIDsParams{Tenant: tenant, Server: server, Tool: id}))
}
