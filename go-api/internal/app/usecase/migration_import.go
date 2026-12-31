package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/app/dsl"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	providers "github.com/langgenius/dify/go-api/internal/provider/usecase"
)

type migrationImport struct {
	apps    *Service
	tools   *providers.Service
	options migration.Options
	result  migration.ImportResult
}

func (m *migrationImport) scope() provider.Scope {
	return provider.Scope{Tenant: m.result.Target.ID, Account: m.result.Target.AccountID}
}

func strField(row migration.Resource, key string) string { v, _ := row[key].(string); return v }

// ImportMigration follows the v1 resource commit order. The caller gets the
// durable mappings even if a later resource fails, so it can report partial
// progress without printing the DSL or provider credentials.
func (s *Service) ImportMigration(ctx context.Context, tools *providers.Service, p migration.Package, override, email string) (migration.ImportResult, error) {
	var result migration.ImportResult
	opts := p.Metadata.Import
	if err := opts.Defaults(); err != nil {
		return result, err
	}
	target, err := s.ResolveMigrationTarget(ctx, p.Metadata, override, email)
	if err != nil {
		return result, err
	}
	ctx = migrationContext(ctx, target)
	if len(p.Workflows) > 0 || len(p.WorkflowTools) > 0 {
		if err := s.requireImport(ctx, domain.Scope{Tenant: target.ID, Account: target.AccountID}, "dsl"); err != nil {
			return result, err
		}
	}
	var refs migration.References
	for i, row := range p.Workflows {
		var doc migration.Resource
		if err := dsl.Decode([]byte(strField(row, "dsl")), &doc); err != nil {
			return result, fmt.Errorf("invalid DSL in workflow %d", i+1)
		}
		refs.Scan(row, doc)
	}
	m := migrationImport{apps: s, tools: tools, options: opts, result: migration.ImportResult{Target: target}}
	m.result.Report.Add("dependency", target.ID, "resolved", "")
	for i, row := range p.API {
		if err := m.api(ctx, row, refs); err != nil {
			return m.result, fmt.Errorf("API tool %d: %w", i+1, err)
		}
	}
	for i, row := range p.MCP {
		if err := m.mcp(ctx, row); err != nil {
			return m.result, fmt.Errorf("MCP tool %d: %w", i+1, err)
		}
	}
	for _, row := range p.Dependencies {
		if row["kind"] != migration.MCP {
			continue
		}
		id := cmp.Or(strField(row, "provider_id"), strField(row, "id"))
		name := cmp.Or(strField(row, "provider_name"), strField(row, "name"))
		found, err := s.Apps.MigrationMCPID(ctx, target.ID, id, id)
		if err != nil {
			return m.result, err
		}
		if found != "" {
			m.result.Report.Add("dependency", id, "available", "")
		} else {
			d := migration.Dependency{Kind: migration.MCP, Name: name, ID: id}
			m.result.Report.Add("dependency", d.Description(), "skipped", refs.MissingMCP(id, name))
		}
	}
	children := map[string]bool{}
	for _, tool := range p.WorkflowTools {
		if id := strField(tool, "app_id"); id != "" {
			children[id] = true
		}
	}
	// Only backing workflows need publication. Import the callers last,
	// when both the backing apps and the tool IDs have been resolved.
	for _, backing := range []bool{true, false} {
		for i, row := range p.Workflows {
			if children[strField(row, "id")] != backing {
				continue
			}
			if err := m.workflow(ctx, row); err != nil {
				return m.result, fmt.Errorf("workflow %d: %w", i+1, err)
			}
		}
		if backing {
			for i, row := range p.WorkflowTools {
				if err := m.workflowTool(ctx, row); err != nil {
					return m.result, fmt.Errorf("workflow tool %d: %w", i+1, err)
				}
			}
		}
	}
	return m.result, nil
}

func (m *migrationImport) workflow(ctx context.Context, row migration.Resource) error {
	raw := strField(row, "dsl")
	id := strField(row, "id")
	if len(m.result.IDs) > 0 {
		var doc migration.Resource
		if err := dsl.Decode([]byte(raw), &doc); err != nil {
			return err
		}
		migration.Rewrite(doc, m.result.IDs)
		encoded, err := dsl.Encode(doc)
		if err != nil {
			return err
		}
		raw = string(encoded)
	}
	out, err := m.apps.MigrateWorkflow(ctx, m.result.Target, m.options, id, raw)
	if out.ID != "" {
		m.result.Map("workflow", strField(row, "name"), out.ID, id)
		m.result.Report.Add("workflow", out.ID, out.Status, "")
	}
	if err != nil {
		return err
	}
	if out.Status != "skipped" && m.options.CreateToken {
		if out.TokenCreated {
			m.result.CreatedTokens++
		} else {
			m.result.ReusedTokens++
		}
	}
	return nil
}

func (m *migrationImport) workflowTool(ctx context.Context, row migration.Resource) error {
	sc := m.scope()
	name, id := strField(row, "name"), strField(row, "id")
	app := strField(row, "app_id")
	app = cmp.Or(m.result.IDs[app], app)
	published, err := m.apps.Apps.MigrationWorkflowPublished(ctx, sc.Tenant, app)
	if errors.Is(err, domain.ErrMissing) {
		m.result.Report.Add(migration.WorkflowTool, cmp.Or(id, name), "unresolved", "Referenced workflow app was not found in the target tenant.")
		return nil
	}
	if err != nil {
		return err
	}
	if !published {
		label, comment := "Migration import", "Published automatically for workflow tool import."
		if _, err := m.apps.Publish(ctx, domain.Scope{Tenant: sc.Tenant, Account: sc.Account, App: app}, domain.Mark{Name: &label, Comment: &comment}); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			m.result.Report.Add(migration.WorkflowTool, cmp.Or(id, name), "unresolved", "Referenced workflow app could not be published.")
			return nil
		}
	}
	if name == "" {
		return errors.New("missing name")
	}
	lookup := ""
	if m.options.IDStrategy == "preserve-id" {
		lookup = id
	}
	existing, err := m.apps.Apps.MigrationWorkflowToolID(ctx, sc.Tenant, app, name, lookup)
	if err != nil {
		return err
	}
	action, err := m.options.Action(migration.WorkflowTool, name, existing)
	if err != nil {
		return err
	}
	dest := existing
	if action != "skipped" {
		p, err := migrationWorkflowTool(row)
		if err != nil {
			return err
		}
		if existing == "" {
			p.Workflow.App = app
			p.Workflow.ImportID = lookup
		} else {
			p.ID = existing
		}
		dest, err = m.tools.PublishTool(ctx, sc, p)
		if err != nil {
			return errors.New("cannot save workflow tool, check its ID, parameters and publication")
		}
	}
	m.result.Map(migration.WorkflowTool, name, dest, id)
	m.result.Report.Add(migration.WorkflowTool, dest, action, "")
	return nil
}
