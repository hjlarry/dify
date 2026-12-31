package repo_test

import (
	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider/repo"
	"slices"
	"testing"
	"time"
)

func TestPluginMigrationInventory(t *testing.T) {
	db := pgtest.Open(t)
	s := repo.Store{Pool: db}
	ctx := t.Context()
	tenant, other := uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, db, sql, args...) }
	exec(`INSERT INTO tenants(id,name,created_at) VALUES ($1,'A','2023-04-03 08:59:24'),($2,'B','2023-04-03 08:59:23'),
 (gen_random_uuid(),'Later','2024-02-02')`, tenant, other)
	exec(`INSERT INTO tenants(name,created_at) SELECT 'T','2024-02-01' FROM generate_series(1,201)`)
	var tenants []string
	err := s.WalkMigrationTenants(ctx, time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC), func(ids []string) error { tenants = append(tenants, ids...); return nil })
	if err != nil || len(tenants) != 202 || tenants[0] != tenant || !slices.IsSorted(tenants[1:]) || len(slices.Compact(tenants)) != 202 {
		t.Fatal("tenant cursor", len(tenants), err)
	}
	exec("INSERT INTO providers(tenant_id,provider_name) VALUES($1,'google'),($2,'another')", tenant, other)
	exec("INSERT INTO tenant_default_models(tenant_id,provider_name,model_name,model_type) VALUES($1,'google','gem','llm')", tenant)
	exec("INSERT INTO provider_models(tenant_id,provider_name,model_name,model_type) VALUES($1,'acme/main/p','llm','llm')", tenant)
	exec("INSERT INTO provider_orders(tenant_id,provider_name,account_id,payment_product_id) VALUES($1,'ordered',gen_random_uuid(),'product')", tenant)
	exec("INSERT INTO provider_model_settings(tenant_id,provider_name,model_name,model_type) VALUES($1,'setting','m','llm')", tenant)
	exec("INSERT INTO tenant_preferred_model_providers(tenant_id,provider_name,preferred_provider_type) VALUES($1,'preferred','custom')", tenant)
	exec("INSERT INTO tool_builtin_providers(tenant_id,provider,user_id,name) VALUES($1,'jina',gen_random_uuid(),'key')", tenant)
	exec(`INSERT INTO workflows(tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 SELECT $1,gen_random_uuid(),'workflow','draft',
 '{"nodes":[{"data":{"type":"tool","provider_type":"builtin","provider_name":"acme/weather/api","provider_id":"wrong"}},
 {"data":{"type":"tool","provider_type":"builtin","provider_name":"time"}},
 {"data":{"type":"tool","provider_type":"api","provider_name":"custom"}}]}','{}',gen_random_uuid(),now() FROM generate_series(1,33)`, tenant)
	exec(`INSERT INTO apps(id,tenant_id,name,mode,app_model_config_id,enable_api,enable_site)
 SELECT md5(n::text)::uuid,$1,'App',CASE WHEN n=1 THEN 'agent-chat' ELSE 'chat' END,md5('m'||n)::uuid,true,true
 FROM generate_series(1,102)n`, tenant)
	exec(`INSERT INTO app_model_configs(id,app_id,agent_mode)
 SELECT app_model_config_id,id,CASE
 WHEN mode='agent-chat' THEN '{"tools":[{"provider_type":"builtin","provider_id":"agent_tool","tool_name":"search"}]}'
 WHEN id=md5('2')::uuid THEN '{"enabled":true,"strategy":"react","tools":[null,{},{"provider_type":"builtin","provider_id":"stepfun","provider_name":"other","tool_name":"x"},{"provider_type":"builtin","provider_id":"bad"}]}'
 ELSE '{"enabled":false,"tools":[{"provider_type":"builtin","provider_id":"ignored","tool_name":"get"}]}' END FROM apps`)
	inventory, err := s.PluginInventory(ctx, tenant)
	expected := []string{"acme/main", "acme/weather", "langgenius/agent_tool", "langgenius/gemini", "langgenius/jina_tool", "langgenius/ordered", "langgenius/preferred", "langgenius/setting", "langgenius/stepfun_tool"}
	if err != nil || inventory.Tenant != tenant || !slices.Equal(inventory.Plugins, expected) {
		t.Fatal(inventory, err)
	}
	var n int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM apps WHERE mode='chat'").Scan(&n); err != nil || n != 101 {
		t.Fatal("extraction modified apps", err, n)
	}
}
