package usecase

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	providers "github.com/langgenius/dify/go-api/internal/provider/usecase"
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

func (s *Service) FinishMigrationExport(ctx context.Context, tools *providers.Service, prepared MigrationExport, extra migration.Tools) (migration.Package, migration.Report, error) {
	source, p, deps := prepared.Source, prepared.Package, prepared.Discovered
	var report migration.Report
	apps := map[string]bool{}
	for _, app := range p.Workflows {
		id := app["id"].(string)
		apps[id] = true
		report.Add("workflow", id, "exported", "")
	}
	seen := map[[2]string]bool{}
	record := func(d migration.Dependency) {
		key := [2]string{d.Kind, d.ID}
		if seen[key] {
			return
		}
		seen[key] = true
		var name any
		if d.Name != "" {
			name = d.Name
		}
		p.Dependencies = append(p.Dependencies, migration.Resource{"kind": d.Kind, "provider_id": d.ID, "provider_name": name, "source": d.Source})
		report.Add("dependency", d.Description(), "dependency-only", d.Instruction())
	}
	// One missing provider must not discard independent apps. Keep provider
	// errors (which may contain configuration or addresses) out of the report.
	for _, name := range migration.ProviderIDs(extra.API, deps, migration.API) {
		item, err := tools.MigrationAPI(ctx, source.ID, name, p.Metadata.Secrets)
		if err != nil {
			report.Add(migration.API, name, "unresolved", "Unable to read the API tool in the source workspace.")
			continue
		}
		p.API = append(p.API, item)
		report.Add(migration.API, name, "exported", "")
	}
	scope := provider.Scope{Tenant: source.ID, Account: source.Owner}
	for _, id := range migration.ProviderIDs(extra.Workflow, deps, migration.WorkflowTool) {
		if source.Owner == "" {
			report.Add(migration.WorkflowTool, id, "unresolved", "No owner account found for source tenant.")
			continue
		}
		item, err := tools.PublishedTool(ctx, scope, id, "")
		if err != nil {
			report.Add(migration.WorkflowTool, id, "unresolved", "Unable to read published workflow tool in the source workspace.")
			continue
		}
		appID, _ := item["workflow_app_id"].(string)
		item["app_id"], item["id"], item["source_tenant_id"] = appID, id, source.ID
		delete(item, "workflow_app_id")
		delete(item, "workflow_tool_id")
		delete(item, "tool")
		p.WorkflowTools = append(p.WorkflowTools, item)
		if !apps[appID] {
			rows, err := s.Apps.MigrationApps(ctx, source.ID, migration.Apps{IDs: []string{appID}})
			if err != nil {
				return migration.Package{}, nil, err
			}
			record(migration.Dependency{Kind: migration.WorkflowTool, ID: appID, Name: rows[0].Name, Source: "workflow_tool_app"})
		}
		report.Add(migration.WorkflowTool, id, "exported", "")
	}
	for _, ref := range migration.ProviderIDs(extra.MCP, deps, migration.MCP) {
		if !p.Metadata.Secrets {
			record(migration.Dependency{Kind: migration.MCP, ID: ref, Source: "mcp_provider"})
			continue
		}
		item, err := tools.MigrationMCP(ctx, source.ID, ref)
		if err != nil {
			report.Add(migration.MCP, ref, "unresolved", "Unable to read MCP provider in the source workspace.")
			continue
		}
		p.MCP = append(p.MCP, item)
		report.Add(migration.MCP, ref, "exported", "")
	}
	for _, d := range deps {
		if d.Kind == migration.Plugin {
			record(d)
		}
	}
	return p, report, ctx.Err()
}
