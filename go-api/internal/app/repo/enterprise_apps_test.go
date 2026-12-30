package repo_test

import (
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestEnterpriseApps(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	a, b, other, version := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site,created_by,workflow_id) VALUES
 ($1,$2,'z','workflow',true,true,$3,$4),($5,$6,'A%_','chat',false,false,NULL,NULL),
 (gen_random_uuid(),$2,'private','agent',true,true,$3,NULL)`, a, sc.Tenant, sc.Account, version, b, other)
	exec(`INSERT INTO workflows(id,tenant_id,app_id,type,version,graph,features,created_by,updated_at)
 VALUES($1,$2,$3,'workflow','v1','{}','{}',$4,now())`, version, sc.Tenant, a, sc.Account)
	exec(`INSERT INTO workflow_runs(tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,created_at)
 SELECT $1,$2,$3,'workflow',source,'v1',status,'account',$4,now()-age FROM
 (VALUES('app-run','running',interval '1 hour'),('plugin','failed',interval '2 hours'),
 ('webhook','stopped',interval '1 hour'),('schedule','partial-succeeded',interval '23 hours'),
 ('app-run','failed',interval '25 hours'),('debugging','failed',interval '1 second')) f(source,status,age)`, sc.Tenant, a, version, sc.Account)
	exec(`INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,invoke_from,status)
 SELECT $1,gen_random_uuid(),'{}','q','[]',0,'a',0,'USD','api',source,'error' FROM (VALUES('debugger'),('service-api'),(NULL)) f(source)`, b)
	links := domain.EnterpriseEndpoints{Webhook: "https://hooks.test/triggers/webhook/"}
	detail := func(id string) domain.View {
		t.Helper()
		v, err := s.EnterpriseApp(ctx, id, links)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	exec("INSERT INTO api_tokens(app_id,type,token) VALUES($1,'app','test1'),($1,'dataset','test2')", a)
	exec("INSERT INTO app_mcp_servers(tenant_id,app_id,name,description,server_code,parameters) VALUES($1,$2,'demo','','mymcp','{}')", sc.Tenant, a)
	view := detail(a)
	if view["published_version_count"] != int64(1) || view["published_version"].(domain.View)["id"] != version || view["failed_invocation_count_24h"] != int64(2) || view["last_invoked_at"] == nil || view["api"].(domain.View)["api_key_count"] != int64(1) || view["mcp_server"] == nil {
		t.Fatal(view)
	}
	exec(`UPDATE workflows SET graph='{"nodes":[{"id":"n","data":{"type":"trigger-webhook"}}],"edges":[]}' WHERE id=$1`, version)
	exec("INSERT INTO app_triggers(tenant_id,app_id,node_id,trigger_type,title,status,updated_at) VALUES($1,$2,'n','trigger-webhook','Hook','enabled',now())", sc.Tenant, a)
	exec("INSERT INTO workflow_webhook_triggers(tenant_id,app_id,node_id,webhook_id,created_by) VALUES($1,$2,'n','call',$3)", sc.Tenant, a, sc.Account)
	view = detail(a)
	if view["site"] != nil || view["api"] != nil || view["mcp_server"] != nil || view["triggers"].([]domain.View)[0]["webhook_url"] != links.Webhook+"call" {
		t.Fatal(view)
	}
	if v := detail(b); v["failed_invocation_count_24h"] != int64(1) || v["published_version"] != nil {
		t.Fatal(v)
	}
	f := domain.EnterpriseFilter{Page: 1, Limit: 1, Ordering: "name.asc"}
	page := func() domain.Page {
		t.Helper()
		p, err := s.EnterpriseApps(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := page(); p.Total != 2 || !p.HasMore || len(p.Data) != 1 || p.Data[0]["id"] != b || p.Data[0]["created_by"] != nil || p.Data[0]["published"] != false || p.Data[0]["invocation_count_24h"] != int64(1) {
		t.Fatal(p)
	}
	f.Page = 2
	if p := page(); p.HasMore || len(p.Data) != 1 || p.Data[0]["id"] != a || p.Data[0]["published"] != true || p.Data[0]["invocation_count_24h"] != int64(4) {
		t.Fatal(p)
	}
	f.Page = 3
	if p := page(); p.Total != 2 || len(p.Data) != 0 || p.Data == nil {
		t.Fatal(p)
	}
	f.Page = 1
	f.Search = "%_"
	f.Workspaces = []string{sc.Tenant, other}
	f.Modes = []string{"chat", "workflow"}
	if p := page(); p.Total != 1 || p.Data[0]["id"] != b {
		t.Fatal(p)
	}
	f.Workspaces = []string{sc.Tenant}
	if p := page(); p.Total != 0 {
		t.Fatal(p)
	}
	exec("UPDATE messages SET created_at=now()-interval '48 hours' WHERE app_id=$1", b)
	if v := detail(b); v["invocation_count_24h"] != int64(0) || v["last_invoked_at"] == nil {
		t.Fatal(v)
	}
}

func TestEnterpriseAgentVersions(t *testing.T) {
	s, sc := fixture(t)
	ctx := t.Context()
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, q, args...) }
	read := func() domain.View {
		t.Helper()
		item, err := s.EnterpriseApp(ctx, sc.App, domain.EnterpriseEndpoints{})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	sc.App = uuid.NewString()
	agent, first, current := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO apps(id,tenant_id,name,mode,enable_api,enable_site) VALUES($1,$2,'A','agent',true,false)`, sc.App, sc.Tenant)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,active_config_snapshot_id)
 VALUES($1,$2,'A','','','roster','imported',$3,$4)`, agent, sc.Tenant, sc.App, current)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot,created_by,version_note)
 VALUES($1,$2,$3,1,'{}',$4,'first'),($5,$2,$3,4,'{}',$4,'latest')`, first, sc.Tenant, agent, sc.Account, current)
	exec(`INSERT INTO agent_config_revisions(tenant_id,agent_id,current_snapshot_id,revision,operation)
 VALUES($1,$2,$3,1,'import_package')`, sc.Tenant, agent, first)
	if item := read(); item["published_version"] != nil || item["published_version_count"] != int64(1) || item["last_invoked_at"] != nil {
		t.Fatal(item)
	}
	exec(`INSERT INTO agent_config_revisions(tenant_id,agent_id,current_snapshot_id,revision,operation,created_at)
 VALUES($1,$2,$3,2,'publish_draft','2026-01-01'),($1,$2,$3,3,'save_current_version','2026-01-02')`, sc.Tenant, agent, current)
	item := read()
	v := item["published_version"].(domain.View)
	if item["published_version_count"] != int64(2) || v["id"] != current || v["version_number"] != int64(2) || v["published_at"] != int64(1767312000) || *v["marked_comment"].(*string) != "latest" || v["created_by"].(domain.View)["id"] != sc.Account {
		t.Fatal(item)
	}
}
