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
}
