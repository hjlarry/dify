package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
)

// The wizard needs the inferred providers before the operator makes the
// manual selection. Keep the corresponding DSL so a later edit cannot change
// what is written after the preview.
type MigrationExport struct {
	Source     migration.Tenant
	Package    migration.Package
	Discovered []migration.Dependency
}

func (s *Service) PrepareMigration(ctx context.Context, selection migration.Selection) (MigrationExport, error) {
	if selection.Source.Name == "" {
		return MigrationExport{}, errors.New("source workspace name is required")
	}
	workspaces, err := s.Apps.MigrationWorkspaces(ctx, selection.Source)
	if err != nil {
		return MigrationExport{}, err
	}
	if len(workspaces) == 0 {
		return MigrationExport{}, errors.New("source workspace missing or id/name mismatch")
	}
	if len(workspaces) > 1 {
		return MigrationExport{}, errors.New("ambiguous source workspace name, specify source_tenant.id")
	}
	source := workspaces[0]
	apps, err := s.Apps.MigrationApps(ctx, source.ID, selection.Apps)
	if err != nil {
		return MigrationExport{}, err
	}
	if err := selection.Import.Defaults(); err != nil {
		return MigrationExport{}, err
	}
	result := MigrationExport{Source: source, Package: migration.NewPackage(selection, source.Workspace, time.Now())}
	for _, app := range apps {
		scope := domain.Scope{Tenant: source.ID, Account: source.Owner, App: app.ID}
		name, raw, err := s.Export(ctx, scope, "", selection.Secrets)
		if err != nil {
			return MigrationExport{}, fmt.Errorf("export app %s: %w", app.ID, err)
		}
		result.Package.Workflows = append(result.Package.Workflows, migration.Resource{
			"id": app.ID, "name": name, "mode": app.Mode, "dsl": string(raw), "source_tenant_id": source.ID,
			"create_app_api_token_on_import": selection.Import.CreateToken,
		})
		if selection.References {
			var doc migration.Resource
			if err := dsl.Decode(raw, &doc); err != nil {
				return MigrationExport{}, fmt.Errorf("discover dependencies of app %s: %w", app.ID, err)
			}
			result.Discovered = append(result.Discovered, migration.Discover(doc)...)
		}
	}
	return result, nil
}
