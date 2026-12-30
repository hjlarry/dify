package app_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestTraceRuntimeSnapshots(t *testing.T) {
	h := shareHost(t, `{"nodes":[]}`)
	ctx, db, s := t.Context(), h.Storage.PG, h.svc
	id := uuid.NewString
	exec := func(q string, args ...any) { t.Helper(); pgtest.Exec(t, db, q, args...) }
	o := run.RunOwner{Tenant: h.Tenant, App: h.app, Workflow: id(), Run: id(), Conversation: id()}
	agent, node, msg := id(), id(), id()
	if err := s.Apps.SaveTraceConfig(ctx, domain.Scope{Tenant: h.Tenant, App: h.app}, "langsmith", `{"api_key":"sealed"}`, nil, true); err != nil {
		t.Fatal(err)
	}
	policy := func(enabled bool) {
		exec(`UPDATE apps SET tracing=json_build_object('enabled',$2::boolean,'tracing_provider','langsmith','capture_agent',true,'capture_content',true)::text WHERE id=$1`, h.app, enabled)
	}
	policy(true)
	exec(`INSERT INTO workflow_runs(id,tenant_id,app_id,workflow_id,type,triggered_from,version,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'workflow','app-run','one','running','account',gen_random_uuid())`, o.Run, o.Tenant, o.App, o.Workflow)
	exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,index,node_id,node_type,title,status,created_by_role,created_by,outputs)
 VALUES($1,$2,$3,$4,'single-step',1,'n','agent','Preview','succeeded','account',gen_random_uuid(),'{"value":"full"}')`, node, o.Tenant, o.App, o.Workflow)
	exec(`INSERT INTO conversations(id,app_id,mode,name,inputs,status,from_source) VALUES($1,$2,'chat','C','{}','normal','api')`, o.Conversation, h.app)
	exec(`INSERT INTO messages(id,app_id,conversation_id,inputs,query,message,message_unit_price,answer,answer_unit_price,currency,from_source,status)
 VALUES($1,$2,$3,'{}','prompt','[]',0,'partial',0,'USD','api','normal')`, msg, h.app, o.Conversation)
	tree := func(source string) domain.TraceSpan {
		t.Helper()
		var raw []byte
		var result domain.TraceTree
		err := db.QueryRow(ctx, `SELECT outer_trace FROM application_trace_runs WHERE source_id=$1`, source).Scan(&raw)
		if err != nil || json.Unmarshal(raw, &result) != nil || len(result.Spans) != 1 {
			t.Fatalf("terminal: %s, %v", raw, err)
		}
		return result.Spans[0]
	}
	s.FreezeWorkflow(ctx, run.Execution{Owner: o, TraceSession: "explicit"})
	policy(false)
	scope := run.AgentScope{Owner: o, Execution: id()}
	a := s.PrepareAgent(ctx, scope, agent, "late", 0)
	if a == nil || a.Session != "explicit" || !a.Content || a.Version != 1 || !a.Sampled || a.Parent == "" || a.Parent != domain.TraceSpanID("agent-attempt:"+a.Invocation) {
		t.Fatal(a)
	}
	if b := s.PrepareAgent(ctx, scope, agent, "", 0); b == nil || *a != *b {
		t.Fatal("retry lost identity", b)
	}
	if b := s.PrepareAgent(ctx, scope, agent, "", 1); b == nil || a.Trace != b.Trace || a.Run != b.Run || a.Invocation == b.Invocation || a.Parent == b.Parent {
		t.Fatal("attempt collision", b)
	}
	scope.ToolInvocation = id()
	if b := s.PrepareAgent(ctx, scope, agent, "", 2); b != nil {
		t.Fatal("tool context", b)
	}
	raw, _ := json.Marshal(a)
	var keys map[string]any
	if json.Unmarshal(raw, &keys) != nil || len(keys) != 8 || strings.Contains(string(raw), "sealed") || keys["parent_span_id"] != a.Parent {
		t.Fatal("execution context", string(raw))
	}
	s.CompleteWorkflow(ctx, o)
	var empty bool
	if err := db.QueryRow(ctx, `SELECT outer_trace IS NULL FROM application_trace_runs WHERE id=$1`, a.Run).Scan(&empty); err != nil || !empty {
		t.Fatal("running workflow closed", err)
	}
	exec(`UPDATE workflow_runs SET status='succeeded',finished_at=now() WHERE id=$1`, o.Run)
	s.CompleteWorkflow(ctx, o)
	if root := tree(o.Run); root.ID != domain.TraceSpanID(o.Run) || root.Name != "workflow" {
		t.Fatal(root)
	}
	policy(true)
	app := run.AgentScope{Owner: o, AppAgent: agent, Message: msg}
	if v := s.PrepareAgent(ctx, app, agent, "", 0); v == nil || v.Session != o.Conversation {
		t.Fatal(v)
	}
	s.CompleteMessage(ctx, o, msg, "cancelled", "")
	s.CompleteMessage(ctx, o, msg, "succeeded", "late")
	root := tree(msg)
	if root.Status != "error" || root.Outputs != "partial" || root.Attributes["message_execution_state"] != "cancelled" || root.Inputs.(map[string]any)["query"] != "prompt" {
		t.Fatal(root)
	}
	o.Conversation, o.Run = "", ""
	preview := run.AgentScope{Owner: o, Execution: node}
	if v := s.PrepareAgent(ctx, preview, agent, "", 0); v == nil || v.Session != node {
		t.Fatal(v)
	}
	s.CompletePreview(ctx, o, node)
	if root := tree(node); root.ID != domain.TraceSpanID(node) || root.Name != "Preview" {
		t.Fatal(root)
	}
	app.Owner.Tenant = id()
	if v := s.PrepareAgent(ctx, app, agent, "", 0); v != nil {
		t.Fatal("foreign trace")
	}
}
