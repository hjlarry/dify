package repo_test

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	"github.com/langgenius/dify/go-api/internal/commercial"
	identity "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/redis/go-redis/v9"
)

func TestMigrationWorkspaceSelection(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	svc := usecase.Service{Apps: s, Auth: &identity.Console{}}
	other := uuid.NewString()
	pgtest.Exec(t, s.Pool, "INSERT INTO tenants(id,name) VALUES ($1,'workspace')", other)
	workspaces, err := s.MigrationWorkspaces(ctx, migration.Workspace{})
	if err != nil || len(workspaces) != 2 {
		t.Fatal(workspaces, err)
	}
	for _, src := range []migration.Workspace{{Name: "workspace"}, {ID: sc.Tenant, Name: "wrong"}, {Name: "missing"}} {
		if _, err := svc.PrepareMigration(ctx, migration.Selection{Source: src}); err == nil {
			t.Fatal("accepted", src)
		}
	}
	sel := migration.Selection{Source: migration.Workspace{ID: sc.Tenant, Name: "workspace"}, References: true, Import: migration.Options{CreateToken: true}}
	tool := uuid.NewString()
	var ids []string
	for _, mode := range []string{"workflow", "advanced-chat"} {
		doc := domain.Document{App: domain.Metadata{Name: mode, Mode: mode}, Workflow: &domain.WorkflowDocument{Graph: map[string]any{
			"nodes": []any{map[string]any{"id": "start", "data": map[string]any{"type": "start"}}, map[string]any{"id": "api", "data": map[string]any{"type": "tool", "provider_type": "api", "provider_id": tool, "provider_name": "example"}}},
			"edges": []any{},
		}}}
		if err := doc.Prepare(domain.ImportOptions{}, sc.Tenant); err != nil {
			t.Fatal(err)
		}
		id, _, _, err := s.Import(ctx, sc, doc, nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	result, err := svc.PrepareMigration(ctx, sel)
	if err != nil || len(result.Package.Workflows) != 0 || result.Source.Owner != sc.Account {
		t.Fatal(result, err)
	}
	sel.Apps.IDs = []string{ids[0], ids[0]}
	result, err = svc.PrepareMigration(ctx, sel)
	if err != nil || len(result.Package.Workflows) != 1 || len(result.Discovered) != 1 || result.Discovered[0].ID != tool || result.Discovered[0].Kind != migration.API {
		t.Fatal(result, err)
	}
	app := result.Package.Workflows[0]
	if app["source_tenant_id"] != sc.Tenant || app["id"] != ids[0] || app["create_app_api_token_on_import"] != true || !strings.Contains(app["dsl"].(string), tool) {
		t.Fatal(app)
	}
	if _, err := s.MigrationApps(ctx, other, sel.Apps); err == nil {
		t.Fatal("cross-tenant selection")
	}
	sel.Apps.IDs = append(sel.Apps.IDs, uuid.NewString())
	if _, err := svc.PrepareMigration(ctx, sel); err == nil {
		t.Fatal("partial export")
	}
	sel.Apps.All = true
	sel.Apps.Modes = []string{"workflow"} // v1 validates the allowlist but exports both supported modes.
	sel.References = false
	result, err = svc.PrepareMigration(ctx, sel)
	if err != nil || len(result.Package.Workflows) != 2 || len(result.Discovered) != 0 || result.Package.Workflows[0]["mode"] != "advanced-chat" {
		t.Fatal(result, err)
	}
}

func TestMigrationTargetAndToken(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	svc := usecase.Service{Apps: s}
	other, editor := uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, s.Pool, "INSERT INTO tenants(id,name) VALUES ($1,'workspace')", other)
	pgtest.Exec(t, s.Pool, "INSERT INTO accounts(id,name,email) VALUES ($1,'Editor','editor@example.test')", editor)
	pgtest.Exec(t, s.Pool, "INSERT INTO tenant_account_joins(tenant_id,account_id,role,current) VALUES($1,$2,'editor',false)", sc.Tenant, editor)
	meta := migration.Metadata{Target: map[string]string{"id": sc.Tenant, "name": "workspace"}}
	target, err := svc.ResolveMigrationTarget(ctx, meta, "", "")
	if err != nil || target.ID != sc.Tenant || target.AccountID != sc.Account || target.Email != "author@example.test" || target.Role != "owner" {
		t.Fatal(target, err)
	}
	meta.Target["name"] = "wrong"
	for _, entry := range [][2]string{{"", ""}, {"workspace", ""}, {other, "editor@example.test"}, {sc.Tenant, "not-member@example.test"}} {
		if _, err := svc.ResolveMigrationTarget(ctx, meta, entry[0], entry[1]); err == nil {
			t.Fatal("target accepted", entry)
		}
	}
	target, err = svc.ResolveMigrationTarget(ctx, meta, sc.Tenant, "editor@example.test")
	if err != nil || target.AccountID != editor || target.Role != "editor" {
		t.Fatal(target, err)
	}
	sc.App, err = s.Create(ctx, sc, domain.Metadata{Mode: "workflow", Name: "Flow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for tenant, want := range map[string]bool{sc.Tenant: true, other: false} {
		if ok, err := s.MigrationAppExists(ctx, tenant, sc.App); err != nil || ok != want {
			t.Fatal(ok, err)
		}
	}
	var wg sync.WaitGroup
	var created atomic.Int32
	for range 16 {
		wg.Go(func() {
			made, err := s.EnsureMigrationKey(ctx, sc)
			if err != nil {
				t.Error(err)
			}
			if made {
				created.Add(1)
			}
		})
	}
	wg.Wait()
	keys, err := s.Keys(ctx, sc)
	if err != nil || created.Load() != 1 || len(keys) != 1 || !strings.HasPrefix(keys[0].Token, "app-") {
		t.Fatal(created.Load(), len(keys), err)
	}
}

func TestMigrationWorkflowConflicts(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	s.Cache = cache
	svc := usecase.Service{Apps: s, Auth: &identity.Console{Enterprise: commercial.CommunityPorts{}, SaaS: commercial.CommunityPorts{}}}
	target, err := svc.ResolveMigrationTarget(ctx, migration.Metadata{}, sc.Tenant, "")
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	const raw = `version: 0.7.0
kind: app
app:
  name: Migrated
  mode: workflow
  import_id: 55555555-5555-4555-a555-555555555555
workflow:
  graph:
    nodes:
    - id: start
      data: {type: start}
    edges: []
`
	opts := migration.Options{CreateToken: true}
	result, err := svc.MigrateWorkflow(ctx, target, opts, id, raw)
	if err != nil || result.ID != id || result.Status != "created" || !result.TokenCreated {
		t.Fatal(result, err)
	}
	if _, err := svc.MigrateWorkflow(ctx, target, opts, id, raw); err == nil {
		t.Fatal("overwrite on conflict")
	}
	changed := strings.Replace(raw, "Migrated", "Updated", 1)
	sc.App = id
	for _, tc := range []struct{ strategy, status, name string }{{"skip", "skipped", "Migrated"}, {"update", "updated", "Updated"}} {
		opts.Conflict = tc.strategy
		result, err = svc.MigrateWorkflow(ctx, target, opts, id, changed)
		if err != nil || result.ID != id || result.Status != tc.status || result.TokenCreated {
			t.Fatal(result, err)
		}
		doc, err := s.Export(ctx, sc, "", false)
		if err != nil || doc.App.Name != tc.name {
			t.Fatal(doc.App, err)
		}
	}
	if keys, err := s.Keys(ctx, sc); err != nil || len(keys) != 1 {
		t.Fatal(len(keys), err)
	}
	opts.IDStrategy = "generate-new-id"
	result, err = svc.MigrateWorkflow(ctx, target, opts, id, raw)
	if err != nil || result.ID == id || result.ID == "55555555-5555-4555-a555-555555555555" || result.Status != "created" || !result.TokenCreated {
		t.Fatal(result, err)
	}
	for _, invalid := range []string{strings.Replace(raw, "0.7.0", "1.0.0", 1), strings.Replace(raw, "mode: workflow", "mode: chat", 1)} {
		if _, err := svc.MigrateWorkflow(ctx, target, opts, id, invalid); err == nil {
			t.Fatal("accepted incompatible workflow")
		}
	}
}

func TestMigrationProviderConflicts(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	a, b := uuid.NewString(), uuid.NewString()
	for _, id := range []string{a, b} {
		pgtest.Exec(t, s.Pool, `INSERT INTO apps(id,tenant_id,name,mode,enable_site,enable_api) VALUES($1,$2,'Flow','workflow',true,true)`, id, sc.Tenant)
		pgtest.Exec(t, s.Pool, `INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,icon,label,description,version,parameter_configuration)
            VALUES($1,$2,$3,$1,$4,'{}','Flow','Operation','published','[]')`, id, sc.Tenant, sc.Account, id)
		pgtest.Exec(t, s.Pool, `INSERT INTO tool_mcp_providers(id,tenant_id,user_id,name,server_identifier,server_url,server_url_hash,authed,tools,identity_mode)
            VALUES($1,$2,$3,$4,$4,'sealed',$4,false,'[]','off')`, id, sc.Tenant, sc.Account, id)
	}
	if published, err := s.MigrationWorkflowPublished(ctx, sc.Tenant, a); err != nil || published {
		t.Fatal(published, err)
	}
	if id, err := s.MigrationWorkflowToolID(ctx, sc.Tenant, a, a, ""); err != nil || id != a {
		t.Fatal(id, err)
	}
	if id, err := s.MigrationWorkflowToolID(ctx, sc.Tenant, a, b, ""); err == nil || id != "" {
		t.Fatal("ambiguous workflow tool", id)
	}
	if id, err := s.MigrationMCPID(ctx, sc.Tenant, a, b); err == nil || id != "" {
		t.Fatal("ambiguous MCP", id)
	}
	if id, err := s.MigrationMCPID(ctx, uuid.NewString(), a, a); err != nil || id != "" {
		t.Fatal("cross-workspace", id, err)
	}
	if id, err := s.MigrationMCPID(ctx, sc.Tenant, b, ""); err != nil || id != b {
		t.Fatal(id, err)
	}
}
