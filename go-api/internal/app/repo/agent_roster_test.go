package repo_test

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestAgentRosterBootstrap(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	role := "  分析师  "
	m := domain.AgentMetadata{Metadata: domain.Metadata{Name: "Ada", Description: "summarize"}, Role: &role}
	created, err := s.CreateAgent(ctx, sc, m)
	if err != nil {
		t.Fatal(err)
	}
	check := func(sc domain.Scope, provider string) {
		t.Helper()
		var published, hasModel, enabled bool
		var model, op, role, version string
		err := s.Pool.QueryRow(ctx, `SELECT a.enable_site OR a.enable_api,g.active_config_is_published,g.active_config_has_model,
 coalesce(v.config_snapshot::jsonb#>>'{model,model_provider}',''), r.operation,g.role,v.id::text
 FROM apps a JOIN sites site ON site.app_id=a.id
 JOIN app_model_configs cfg ON cfg.id=a.app_model_config_id AND cfg.app_id=a.id
 JOIN agents g ON g.app_id=a.id AND g.backing_app_id=a.id AND g.tenant_id=a.tenant_id AND g.id=$1
 JOIN agent_config_snapshots v ON v.agent_id=g.id AND v.id=g.active_config_snapshot_id AND v.version=1
 JOIN agent_config_revisions r ON r.agent_id=g.id AND r.current_snapshot_id=v.id AND r.revision=1
 WHERE a.id=$2 AND a.tenant_id=$3 AND a.mode='agent'`, sc.Agent, sc.App, sc.Tenant).Scan(&enabled, &published, &hasModel, &model, &op, &role, &version)
		if err != nil || enabled || published || op != "create_version" || role != "分析师" || model != provider || hasModel != (provider != "") {
			t.Fatal(err, enabled, published, op, role, model, hasModel)
		}
	}
	check(created, "")
	if _, err = s.CreateAgent(ctx, sc, m); !errors.Is(err, domain.ErrAgentNameConflict) {
		t.Fatal(err)
	}
	var count int
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM apps WHERE tenant_id=$1", sc.Tenant).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type) VALUES($1,'openai','demo','llm')`, sc.Tenant)
	m.Name = "Bob"
	other, err := s.CreateAgent(ctx, sc, m)
	if err != nil {
		t.Fatal(err)
	}
	check(other, "langgenius/openai/openai")
	thread, err := s.AgentBuild(ctx, created)
	if err != nil || thread.Ready || thread.Conversation == "" || thread.AppID != created.App {
		t.Fatal(thread, err)
	}
	editor := created
	editor.Account = uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO accounts(id,name,email) VALUES($1,'Editor','editor@example.test')`, editor.Account)
	pgtest.Exec(t, s.Pool, `INSERT INTO tenant_account_joins(account_id,tenant_id,role,current) VALUES($1,$2,'editor',true)`, editor.Account, editor.Tenant)
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Go(func() {
			b, err := s.AgentBuild(ctx, editor)
			if err != nil {
				t.Error(err)
			}
			ids[i] = b.Conversation
		})
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] || id == thread.Conversation {
			t.Fatal(ids)
		}
	}
	if err = s.Pool.QueryRow(ctx, "SELECT count(*) FROM conversations WHERE app_id=$1", created.App).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	pgtest.Exec(t, s.Pool, "UPDATE conversations SET is_deleted=true WHERE id=$1", thread.Conversation)
	fresh, err := s.AgentBuild(ctx, created)
	if err != nil || fresh.Conversation == thread.Conversation {
		t.Fatal(err, fresh)
	}
	editor.Tenant = uuid.NewString()
	if _, err = s.AgentBuild(ctx, editor); !errors.Is(err, domain.ErrMissing) {
		t.Fatal(err)
	}
}
