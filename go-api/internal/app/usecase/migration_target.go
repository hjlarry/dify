package usecase

import (
	"cmp"
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
)

func (s *Service) ResolveMigrationTarget(ctx context.Context, meta migration.Metadata, override, email string) (migration.Target, error) {
	selector := cmp.Or(override, meta.Target["name"], meta.Target["id"])
	if selector == "" {
		return migration.Target{}, errors.New("provide --target-tenant or metadata.target_tenant")
	}
	var rows []migration.Tenant
	var err error
	if id := meta.Target["id"]; override == "" && uuid.Validate(id) == nil {
		rows, err = s.Apps.MigrationWorkspaces(ctx, migration.Workspace{ID: id, Name: meta.Target["name"]})
	} else {
		if uuid.Validate(selector) == nil {
			rows, err = s.Apps.MigrationWorkspaces(ctx, migration.Workspace{ID: selector})
		}
		if err == nil && len(rows) == 0 {
			rows, err = s.Apps.MigrationWorkspaces(ctx, migration.Workspace{Name: selector})
		}
	}
	if err != nil {
		return migration.Target{}, err
	}
	if len(rows) == 0 {
		return migration.Target{}, errors.New("target workspace missing or id/name mismatch")
	}
	if len(rows) != 1 {
		return migration.Target{}, errors.New("ambiguous target workspace name, specify the workspace ID")
	}
	op, err := s.Apps.MigrationOperator(ctx, rows[0].ID, email)
	if err != nil {
		return migration.Target{}, err
	}
	return migration.Target{Workspace: rows[0].Workspace, Operator: op}, nil
}
