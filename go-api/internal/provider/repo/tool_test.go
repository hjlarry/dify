package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
)

func TestToolProviderScope(t *testing.T) {
	ctx := t.Context()
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	tenant, owner, member, other := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	sc := domain.Scope{Tenant: tenant, Account: owner}
	reader := domain.Scope{Tenant: tenant, Account: member}
	id, _ := domain.ToolID("jina")
	key := domain.Target{Provider: id}
	create := domain.Edit{Action: domain.Create, Target: key, Encrypted: "hidden"}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := s.EditTool(ctx, sc, create, "only_me"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	list, err := s.ToolCredentials(ctx, sc, id, "")
	if err != nil || len(list) != 6 || !list[0].Default {
		t.Fatal("concurrent create", len(list), err)
	}
	for i, item := range list {
		if (i == 0) != item.Default {
			t.Fatal("duplicate default")
		}
	}
	chosen := list[1].ID
	if rows, err := s.ToolCredentials(ctx, reader, id, chosen); err != nil || len(rows) != 0 {
		t.Fatal("private credential exposed")
	}
	if _, err = s.EditTool(ctx, reader, domain.Edit{Action: domain.Activate, Target: key, ID: chosen}, ""); !errors.Is(err, domain.ErrCredentialMissing) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE tool_builtin_providers SET visibility='partial_members',provider='jina' WHERE id=$1", chosen)
	pgtest.Exec(t, db, "INSERT INTO credential_permissions(tenant_id,credential_type,credential_id,account_id) VALUES ($1,'builtin_tool_provider',$2,$3)", tenant, chosen, member)
	if rows, err := s.ToolCredentials(ctx, reader, id, chosen); err != nil || len(rows) != 1 || len(rows[0].Members) != 1 {
		t.Fatal("partial alias", err)
	}
	if _, err = s.EditTool(ctx, reader, domain.Edit{Action: domain.Activate, Target: key, ID: chosen}, ""); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ToolCredentials(ctx, sc, id, ""); err != nil || rows[0].ID != chosen || !rows[0].Default {
		t.Fatal("default swap")
	}
	if _, err = s.EditTool(ctx, sc, domain.Edit{Action: domain.Update, Target: key, ID: chosen, Previous: "stale", Encrypted: "new"}, ""); !errors.Is(err, domain.ErrCredentialChanged) {
		t.Fatal(err)
	}
	pgtest.Exec(t, db, "UPDATE credential_permissions SET has_permission=false")
	if rows, err := s.ToolCredentials(ctx, reader, id, ""); err != nil || len(rows) != 0 {
		t.Fatal("permission revocation")
	}
	if _, err = s.EditTool(ctx, sc, domain.Edit{Action: domain.Remove, Target: key, ID: chosen}, ""); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM credential_permissions WHERE credential_id=$1", chosen).Scan(&n); err != nil || n != 0 {
		t.Fatal("leftover grant", err)
	}
	api, mcp, workflow, app, rev := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, db, "INSERT INTO tool_api_providers(id,tenant_id,user_id,name,schema,schema_type_str,tools_str,icon,credentials_str,description,custom_disclaimer) VALUES ($1,$2,$3,'api','{}','openapi','[]','','{}','','')", api, tenant, owner)
	pgtest.Exec(t, db, "INSERT INTO tool_mcp_providers(id,tenant_id,user_id,name,server_identifier,server_url,server_url_hash,authed,tools) VALUES ($1,$2,$3,'mcp','server','opaque','hash',true,'[]')", mcp, tenant, owner)
	pgtest.Exec(t, db, "INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,icon,description) VALUES ($1,$2,$3,$4,'flow','','')", workflow, tenant, owner, app)
	pgtest.Exec(t, db, "INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES ($1,$2,$3,'App','workflow',true,true)", app, tenant, rev)
	pgtest.Exec(t, db, "INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','draft','{}','{}',now())", rev, tenant, app, owner)
	if _, err := s.WorkflowTool(ctx, tenant, workflow); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("draft pointer resolved", err)
	}
	pgtest.Exec(t, db, "UPDATE workflows SET version='published' WHERE id=$1", rev)
	if p, err := s.WorkflowTool(ctx, tenant, workflow); err != nil || p.Workflow != rev {
		t.Fatal(err)
	}
	newer := uuid.NewString()
	pgtest.Exec(t, db, "UPDATE tool_workflow_providers SET version='published' WHERE id=$1", workflow)
	pgtest.Exec(t, db, "INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'workflow','new','changed','{}',now())", newer, tenant, app, owner)
	pgtest.Exec(t, db, "UPDATE apps SET workflow_id=$1 WHERE id=$2", newer, app)
	if p, err := s.WorkflowTool(ctx, tenant, workflow); err != nil || p.Workflow != rev || p.Version != "published" || p.Graph != "{}" {
		t.Fatal("tool followed latest publish", err)
	}
	pgtest.Exec(t, db, "UPDATE workflows SET version='published' WHERE id=$1", newer)
	if _, err := s.WorkflowTool(ctx, tenant, workflow); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("ambiguous tool version", err)
	}
	pgtest.Exec(t, db, "UPDATE tool_workflow_providers SET version='missing' WHERE id=$1", workflow)
	if _, err := s.WorkflowTool(ctx, tenant, workflow); !errors.Is(err, domain.ErrMissing) {
		t.Fatal("missing pin fell back to current version", err)
	}
	if p, err := s.APITool(ctx, tenant, api); err != nil || p.Name != "api" {
		t.Fatal(err)
	}
	for _, v := range []string{mcp, "server"} {
		if p, err := s.MCPTool(ctx, tenant, v); err != nil || p.ID != mcp {
			t.Fatal(err)
		}
	}
	if _, err := s.APITool(ctx, other, api); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err := s.MCPTool(ctx, other, "server"); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
	if _, err := s.WorkflowTool(ctx, other, workflow); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}
