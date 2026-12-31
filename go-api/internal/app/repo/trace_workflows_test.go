package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/platform/telemetry"
)

func TestTraceWorkflowScopedHistory(t *testing.T) {
	s, sc := fixture(t)
	s.Objects = blob.Local{Root: t.TempDir()}
	ctx := t.Context()
	id := uuid.NewString
	app, err := s.Create(ctx, sc, domain.Metadata{Name: "Trace", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	toolApp, err := s.Create(ctx, sc, domain.Metadata{Name: "Tool", Mode: "workflow"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	run, wf, sub, tool, call, child := id(), id(), id(), id(), id(), id()
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, s.Pool, sql, args...) }
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by,inputs,outputs,finished_at)
 VALUES($1,$2,$3,$4,'workflow','app-run','one','succeeded','account',$5,'{"sys.query":"input"}','{}',now())`, run, sc.Tenant, app, wf, sc.Account)
	node := func(execution, tenant, owner, workflow, source, kind, status, ref string, parentWorkflow, parentCall any) {
		t.Helper()
		exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,workflow_run_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,outputs,node_execution_id,triggered_from_workflow_id,triggered_from_node_execution_id)
 VALUES($1,$2,$3,$4,$5,$6,1,'n',$7,'Node',$8,'account',$9,'{"value":"preview"}',$10,$11,$12)`, execution, tenant, owner, workflow, run, source, kind, status, sc.Account, ref, parentWorkflow, parentCall)
	}
	node(tool, sc.Tenant, app, wf, "workflow-run", "tool", "succeeded", call, nil, nil)
	node(child, sc.Tenant, toolApp, sub, "workflow-tool", "llm", "succeeded", id(), wf, call)
	node(id(), sc.Tenant, toolApp, sub, "workflow-run", "llm", "succeeded", id(), nil, nil)
	node(id(), sc.Tenant, app, wf, "workflow-run", "agent", "paused", id(), nil, nil)
	node(id(), sc.Tenant, toolApp, sub, "workflow-tool", "llm", "succeeded", id(), id(), call)
	node(id(), sc.Tenant, toolApp, sub, "workflow-tool", "llm", "succeeded", id(), wf, id())
	node(id(), id(), toolApp, sub, "workflow-tool", "llm", "succeeded", id(), wf, call)
	key, file := id(), id()
	full := []byte(`{"value":"full","usage":{"prompt_tokens":13,"completion_tokens":4}}`)
	if err = s.Objects.Create(ctx, key, full); err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO upload_files(id,tenant_id,storage_type,key,name,size,extension,created_by) VALUES($1,$2,'local',$3,'data.json',$4,'json',$5)`, file, sc.Tenant, key, len(full), sc.Account)
	exec(`INSERT INTO workflow_node_execution_offload (tenant_id,app_id,node_execution_id,type,file_id) VALUES($1,$2,$3,'outputs',$4)`, sc.Tenant, toolApp, child, file)
	snap := domain.TraceSnapshot{Ref: domain.TraceRunRef{Tenant: sc.Tenant, App: app, ID: id()}, Source: run, Kind: "workflow", Content: true}
	w, err := s.TraceWorkflowRecord(ctx, snap)
	if err != nil || w.Workflow != wf || w.Query != "input" || w.End.IsZero() || len(w.Nodes) != 2 {
		t.Fatalf("workflow %+v: %v", w, err)
	}
	got := map[string]domain.TraceNode{}
	for _, n := range w.Nodes {
		got[n.ID] = n
	}
	if got[child].ToolParent != tool || got[child].Outputs["value"] != "full" || got[tool].Outputs["value"] != "preview" {
		t.Fatal(got)
	}
	scope := telemetry.Scope{Tenant: sc.Tenant, App: app}
	exec("UPDATE workflow_runs SET total_tokens=17 WHERE id=$1", run)
	v, err := s.EnterpriseWorkflow(ctx, scope, run, false)
	if err != nil || v.AppName != "Trace" || v.Trigger != "app-run" || v.Version != "one" || v.User != sc.Account || v.Workflow != wf || v.Query != "input" || v.Message != "" || v.Conversation != "" || v.Usage.Total != 17 || v.Usage.Prompt == nil || *v.Usage.Prompt != 13 || v.Usage.Completion == nil || *v.Usage.Completion != 4 || len(v.Nodes) != 1 || v.Nodes[0].Execution != call || v.Nodes[0].Index != 1 {
		t.Fatalf("run projection: %+v %v", v, err)
	}
	if _, err = s.EnterpriseWorkflow(ctx, scope, tool, true); !errors.Is(err, domain.ErrTraceSource) {
		t.Fatal("run-owned node accepted as draft", err)
	}
	if _, err = s.EnterpriseWorkflow(ctx, telemetry.Scope{Tenant: sc.Tenant, App: toolApp}, run, false); !errors.Is(err, domain.ErrTraceSource) {
		t.Fatal("cross-app trace", err)
	}
	draft := id()
	exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,outputs,process_data,execution_metadata,elapsed_time,finished_at)
 VALUES($1,$2,$3,$4,'single-step',1,'model','llm','Query','succeeded','account',$5,
 '{"usage":{"prompt_tokens":2.0,"completion_tokens":5}}','{"model_provider":"provider","model_name":"name"}',
 '{"total_tokens":7,"total_price":"0.91","currency":"USD","loop_index":0,"loop_id":"parent"}',0.36,now())`, draft, sc.Tenant, app, wf, sc.Account)
	v, err = s.EnterpriseWorkflow(ctx, scope, draft, true)
	if err != nil || v.Run != draft || v.User != sc.Account || v.AppName != "Trace" || len(v.Nodes) != 1 {
		t.Fatalf("draft: %+v %v", v, err)
	}
	n := v.Nodes[0]
	if n.Execution != draft || n.Type != "llm" || n.Usage.Model != "name" || n.Usage.Provider != "provider" || n.Usage.Total != 7 || n.Usage.Prompt == nil || *n.Usage.Prompt != 2 || n.Usage.Completion == nil || *n.Usage.Completion != 5 || n.Price != .91 || n.Currency != "USD" || n.LoopIndex == nil || *n.LoopIndex != 0 || n.Elapsed != .36 {
		t.Fatal(n)
	}
	exec("UPDATE workflow_runs SET status='paused' WHERE id=$1", run)
	if _, err = s.EnterpriseWorkflow(ctx, scope, run, false); !errors.Is(err, domain.ErrTraceSource) {
		t.Fatal("paused workflow exported", err)
	}
	exec("UPDATE workflow_runs SET status='succeeded' WHERE id=$1", run)
	snap.Source = tool
	if n, err := s.TracePreviewRecord(ctx, snap); err != nil || n.ID != tool {
		t.Fatalf("preview %+v: %v", n, err)
	}
	snap.Source = child
	if _, err = s.TracePreviewRecord(ctx, snap); !errors.Is(err, domain.ErrTraceSource) {
		t.Fatal(err)
	}
	snap.Source = run
	exec(`UPDATE upload_files SET tenant_id=$2 WHERE id=$1`, file, id())
	if _, err = s.EnterpriseWorkflow(ctx, scope, run, false); !errors.Is(err, domain.ErrTracePayload) {
		t.Fatal("foreign offload", err)
	}
	if _, err = s.TraceWorkflowRecord(ctx, snap); !errors.Is(err, domain.ErrTracePayload) {
		t.Fatal(err)
	}
}
