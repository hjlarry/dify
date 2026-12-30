package transport_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestLogExportAgentRows(t *testing.T) {
	f := setup(t)
	app, target, _ := exportFixture(t, f, "agent")
	flow, _, _ := exportFixture(t, f, "workflow")
	sc := domain.Scope{Tenant: f.tenant, Agent: target, Account: f.account, App: app}
	conv, workflow, run := uuid.NewString(), uuid.NewString(), uuid.NewString()
	pgtest.Exec(t, f.db, `INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source,from_account_id)
 VALUES($1,$2,'agent','Direct','{}','normal','console',$3)`, conv, app, sc.Account)
	pgtest.Exec(t, f.db, `INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,invoke_from,status)
 SELECT md5(n::text)::uuid,$1,$2,'{}','q','[]',0,n::text,0,'USD','console','2026-01-01'::timestamp+n*interval '1 second','service-api',CASE WHEN n=2 THEN 'error' ELSE 'normal' END FROM generate_series(1,201) n`, app, conv)
	pgtest.Exec(t, f.db, `INSERT INTO message_feedbacks(app_id,conversation_id,message_id,from_source,rating,content)
 VALUES($1,$2,md5('2')::uuid,'user','like','good')`, app, conv)
	pgtest.Exec(t, f.db, `INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'n','roster_agent',$4,'{}','published')`, sc.Tenant, flow, workflow, target)
	pgtest.Exec(t, f.db, `INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'workflow','app-run','published','succeeded','account',$5)`, run, sc.Tenant, flow, workflow, sc.Account)
	// The node and a message have the same UUID and timestamp. They are distinct rows.
	pgtest.Exec(t, f.db, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,outputs,created_at,created_by_role,created_by)
 VALUES(md5('2')::uuid,$1,$2,$3,$4,'workflow-run',1,'n','agent','Ask','retry','{"answer":"node"}','2026-01-01 00:00:02','account',$5)`, sc.Tenant, flow, workflow, run, sc.Account)
	selection := domain.LogSelection{Scopes: []string{"webapp", "service-api", "workflow"}}
	counts, err := f.store.AgentPreview(t.Context(), sc, selection)
	if err != nil || counts.Rows != 202 || counts.Logs != 2 {
		t.Fatal(counts, err)
	}
	var i int
	var prev time.Time
	err = f.store.AgentExport(t.Context(), sc, selection, func(r domain.LogRow) error {
		i++
		if r.Created.Before(prev) || r.Account != sc.Account {
			t.Fatal(i, r)
		}
		prev = r.Created
		switch i {
		case 1:
			// Newly inserted messages are outside the staged selection even when backdated.
			pgtest.Exec(t, f.db, `INSERT INTO messages(app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,created_at,invoke_from) VALUES($1,$2,'{}','late','[]',0,'late',0,'USD','api','2026-01-01 00:02:25','web-app')`, app, conv)
		case 2:
			if r.Source != "WebApp" || r.Status != "failed" || r.Rating != "like" || r.Feedback != "good" {
				t.Fatal(r)
			}
		case 3:
			if r.Source != "Workflow" || r.Status != "paused" || r.Input != "Ask" || r.Response != "node" || r.Message != r.Conversation {
				t.Fatal(r)
			}
		default:
			if r.Source != "WebApp" || r.Input != "q" || r.Status != "success" {
				t.Fatal(r)
			}
		}
		return nil
	})
	if err != nil || i != 202 {
		t.Fatal(i, err)
	}
	i = 0
	err = f.store.AgentExport(t.Context(), sc, selection, func(r domain.LogRow) error {
		i++
		if i == 100 {
			pgtest.Exec(t, f.db, `UPDATE agents SET app_id=gen_random_uuid() WHERE id=$1`, target)
		}
		return nil
	})
	if !errors.Is(err, domain.ErrAgentMissing) || i != 100 {
		t.Fatal(i, err)
	}
}
