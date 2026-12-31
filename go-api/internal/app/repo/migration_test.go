package repo_test

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/app/domain/migration"
	"github.com/langgenius/dify/go-api/internal/app/usecase"
	identity "github.com/langgenius/dify/go-api/internal/identity/usecase"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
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
