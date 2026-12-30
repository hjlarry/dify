package repo_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/blob"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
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
	full := []byte(`{"value":"full"}`)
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
	if _, err = s.TraceWorkflowRecord(ctx, snap); !errors.Is(err, domain.ErrTracePayload) {
		t.Fatal(err)
	}
}
