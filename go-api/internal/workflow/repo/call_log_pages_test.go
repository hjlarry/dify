package repo_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func TestCallLogCheckpoint(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	w, _, event := checkpointRun(t, s)
	ctx := t.Context()
	if err := s.CheckpointChild(ctx, w.CallPermit, event); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordChildUsage(ctx, w.CallPermit, event); err != nil {
		t.Fatal(err)
	}
	p := w.Parent
	reader := domain.Principal{Tenant: p.Tenant, App: p.App, Role: "account", User: uuid.NewString()}
	var app string
	if err := s.Pool.QueryRow(ctx, "SELECT app_id::text FROM messages WHERE id=$1", w.ID).Scan(&app); err != nil {
		t.Fatal(err)
	}
	native := domain.CallLogOrigin{Principal: reader, Agent: w.Record.Target.ID, SourceCall: w.ID}
	native.App = app
	result, err := s.InspectCalls(ctx, native, domain.CallLogQuery{Limit: 2})
	if err != nil || result.Target == nil || result.Target.Usage == nil || result.Target.Usage.Total != 7 || len(result.Page.Items) != 0 {
		t.Fatal(result, err)
	}
	pgtest.Exec(t, s.Pool, `INSERT INTO workflow_app_logs(tenant_id,app_id,workflow_id,workflow_run_id,created_from,created_by_role,created_by)
 SELECT r.tenant_id,r.app_id,r.workflow_id,r.id,'service-api',r.created_by_role,r.created_by FROM workflow_runs r
 WHERE r.id=$1 AND NOT EXISTS(SELECT 1 FROM workflow_app_logs l WHERE l.workflow_run_id=r.id)`, p.WorkflowRun)
	execution := uuid.NewString()
	pgtest.Exec(t, s.Pool, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,node_execution_id)
 SELECT $1,tenant_id,app_id,workflow_id,id,'workflow-run',1,'agent','agent','Agent','running',created_by_role,created_by,$2 FROM workflow_runs WHERE id=$3`, execution, p.Execution, p.WorkflowRun)
	origin := domain.CallLogOrigin{Principal: reader, Mode: "workflow", Run: p.WorkflowRun, Execution: execution}
	page, err := s.InspectCalls(ctx, origin, domain.CallLogQuery{Limit: 1})
	if err != nil || len(page.Page.Items) != 1 || page.Page.Items[0].ID != w.ID {
		t.Fatal(page, err)
	}
	detail, err := s.InspectCalls(ctx, origin, domain.CallLogQuery{Call: w.ID, Limit: 50})
	if err != nil || detail.Detail == nil || detail.Detail.Usage == nil || detail.Detail.Usage.ID != result.Target.Usage.ID || detail.Detail.TargetName != "Child" {
		t.Fatal(detail, err)
	}
	raw, _ := json.Marshal(detail)
	for _, private := range []string{"private", "confidential", w.Token, "input_data", "dispatch_token", "storage_key"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("leaked %q", private)
		}
	}
	// Exercise paging and a nested handoff whose usage must disappear
	// when the same reader can no longer open the child Agent.
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_call_parent_runs(id,tenant_id,app_id,root_run_id,parent_agent_id,principal_kind,principal_id,surface,deadline_at,conversation_id,parent_call_id,native_run_id)
 SELECT k.id,k.tenant_id,m.app_id,k.root_run_id,k.target_id,p.principal_kind,p.principal_id,'agent_app',now(),k.context_id,k.id,k.execution_ref::uuid
 FROM agent_calls k JOIN messages m ON m.id=k.id JOIN agent_call_parent_runs p ON p.id=k.parent_run_id WHERE k.id=$1`, w.ID)
	pgtest.Exec(t, s.Pool, `INSERT INTO agent_calls(id,tenant_id,parent_run_id,root_run_id,target_kind,target_id,idempotency_digest,request_fingerprint,status,material_ids,created_at,execution_ref)
 SELECT gen_random_uuid(),tenant_id,id,root_run_id,'temporary',gen_random_uuid(),n::text,'task','outcome_unknown','[]',now(),
 CASE WHEN n<=101 THEN gen_random_uuid()::text END
 FROM agent_call_parent_runs CROSS JOIN generate_series(1,102) n WHERE id=$1`, w.ID)
	svc := workflow.Service{Runs: s}
	for _, permitted := range []bool{true, false} {
		lookups := 0
		v, err := svc.CallUsage(ctx, origin, func(id string) (string, error) {
			lookups++
			if id != native.Agent {
				t.Fatalf("unexpected child %s", id)
			}
			if permitted {
				return app, nil
			}
			return "", nil
		})
		if err != nil || lookups != 1 || v.Summary.Reported != 1 || *v.Summary.Tokens != 7 {
			t.Fatal(v, err, lookups)
		}
		if permitted && (v.Summary.Unknown != 101 || v.Summary.Unconfirmed != 1) || !permitted && (v.Summary.Unknown != 0 || v.Summary.Unconfirmed != 0) {
			t.Fatal(permitted, v.Summary)
		}
	}
	origin.Tenant = uuid.NewString()
	if _, err = s.InspectCalls(ctx, origin, domain.CallLogQuery{Call: w.ID, Limit: 1}); !errors.Is(err, domain.ErrNoRun) {
		t.Fatal(err)
	}
}
