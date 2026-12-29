package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/conversation/domain"
	run "github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func (h *host) nativeApp(config string) (string, string) {
	h.t.Helper()
	h.req.Mode = "agent"
	h.exec("UPDATE apps SET mode='agent',workflow_id=NULL WHERE id=$1", h.req.App)
	id, version := uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agents(id,tenant_id,app_id,name,description,role,scope,source,active_config_snapshot_id) VALUES ($1,$2,$3,'Agent','','','roster','agent_app',$4)`, id, h.c.Tenant, h.req.App, version)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,1,$4)`, version, h.c.Tenant, id, config)
	return id, version
}

func (h *host) publishAgent(id, version string, n int) {
	h.t.Helper()
	h.exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES($1,$2,$3,$4,$5,'publish_draft')`, uuid.NewString(), h.c.Tenant, id, version, n)
	h.exec("UPDATE agents SET active_config_snapshot_id=$2 WHERE id=$1", id, version)
}

func (h *host) agentTurn(conversation string) domain.Turn {
	h.t.Helper()
	ctx := h.t.Context()
	req := h.req
	req.Conversation = conversation
	turn, _, err := h.s.Store.Prepare(ctx, req)
	if err != nil {
		h.t.Fatal(err)
	}
	turn.Inputs = json.RawMessage("{}")
	return turn
}

func TestPublishedAgentGeneration(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	id, version := h.nativeApp(`{"name":"v1"}`)
	turn := h.agentTurn("")
	if _, err := h.s.Store.AgentVersion(ctx, turn); !errors.Is(err, domain.ErrAgentNotPublished) {
		t.Fatal(err)
	}
	h.publishAgent(id, version, 1)
	got, err := h.s.Store.AgentVersion(ctx, turn)
	if err != nil || got.Agent != id || got.Snapshot != version || got.Config != `{"name":"v1"}` {
		t.Fatal(got, err)
	}
	if err := h.s.Store.AdmitDirect(ctx, &turn, 2); err != nil {
		t.Fatal(err)
	}
	workspace, binding, next := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref) VALUES($1,$2,$3,'conversation',$4,'root','private-w')`, workspace, h.c.Tenant, h.req.App, turn.Conversation)
	h.exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref) VALUES($1,$2,$3,$4,$5,$6,'snapshot','private-b')`, binding, h.c.Tenant, h.req.App, workspace, id, version)
	h.exec("UPDATE conversations SET agent_workspace_binding_id=$1 WHERE id=$2", binding, turn.Conversation)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,2,'{}')`, next, h.c.Tenant, id)
	h.publishAgent(id, next, 2)
	old := h.agentTurn(turn.Conversation)
	if v, err := h.s.Store.AgentVersion(ctx, old); err != nil || v != got {
		t.Fatal(v, err)
	}
	if v, err := h.s.Store.AgentVersion(ctx, h.agentTurn("")); err != nil || v.Snapshot != next {
		t.Fatal(v, err)
	}
	h.exec("UPDATE agent_workspaces SET owner_id=$2 WHERE id=$1", workspace, uuid.NewString())
	if _, err := h.s.Store.AgentVersion(ctx, old); !errors.Is(err, run.ErrAgentBinding) {
		t.Fatal(err)
	}
	old.User = uuid.NewString()
	if _, err := h.s.Store.AgentVersion(ctx, old); !errors.Is(err, domain.ErrConversation) {
		t.Fatal(err)
	}
}

type allocating struct {
	ready            chan struct{}
	count, destroyed atomic.Int32
}

func (a *allocating) Allocate(ctx context.Context, r run.AllocateAgentBinding) (run.AgentAllocation, error) {
	n := a.count.Add(1)
	if a.ready != nil {
		if n == 2 {
			close(a.ready)
		}
		select {
		case <-ctx.Done():
			return run.AgentAllocation{}, ctx.Err()
		case <-a.ready:
		}
	}
	return run.AgentAllocation{BindingRef: "binding-" + r.Binding, WorkspaceRef: "workspace-" + r.Workspace}, nil
}
func (a *allocating) Destroy(_ context.Context, p run.AgentAllocation, workspace bool) error {
	if p.BindingRef == "" || !workspace {
		return run.ErrAgentBinding
	}
	a.destroyed.Add(1)
	return nil
}

func TestAgentParticipantRaces(t *testing.T) {
	h := newHost(t, greeting)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id, version := h.nativeApp(`{"name":"v1"}`)
	h.publishAgent(id, version, 1)
	turn := h.agentTurn("")
	v, err := h.s.Store.AgentVersion(ctx, turn)
	if err != nil {
		t.Fatal(err)
	}
	allocator := &allocating{ready: make(chan struct{})}
	svc := h.s.Workflows.AgentSessions(allocator)
	scope := v.Scope(turn)
	if _, err := svc.Open(ctx, scope); !errors.Is(err, run.ErrAgentBinding) {
		t.Fatal(err)
	}
	if err = h.s.Store.AdmitDirect(ctx, &turn, 2); err != nil {
		t.Fatal(err)
	}
	wrong := scope
	wrong.Owner.User = uuid.NewString()
	if _, err := svc.Open(ctx, wrong); !errors.Is(err, run.ErrAgentBinding) {
		t.Fatal(err)
	}
	wrong = scope
	wrong.AppVersion = uuid.NewString()
	if _, err := svc.Open(ctx, wrong); !errors.Is(err, run.ErrAgentConflict) {
		t.Fatal(err)
	}
	opened := make(chan run.AgentSession, 2)
	for range 2 {
		go func() {
			session, err := svc.Open(ctx, scope)
			if err != nil {
				t.Error(err)
			}
			opened <- session
		}()
	}
	first, second := <-opened, <-opened
	if first.Participant == "" || first.Participant != second.Participant || first.Workspace != second.Workspace || first.BackendRef != "binding-"+first.Participant || allocator.count.Load() != 2 || allocator.destroyed.Load() != 1 || h.count("agent_workspace_bindings") != 1 || h.count("agent_workspaces") != 1 {
		t.Fatal(first, second)
	}
	snapshot := obj{"messages": []any{obj{"kind": "request", "content": "stored"}}, "seq": json.Number("9007199254740993")}
	saved, err := svc.Save(ctx, first, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Save(ctx, second, obj{"seq": 1}); !errors.Is(err, run.ErrAgentConflict) {
		t.Fatal(err)
	}
	next := h.agentTurn(turn.Conversation)
	if err = h.s.Store.AdmitDirect(ctx, &next, 2); err != nil {
		t.Fatal(err)
	}
	restored, err := svc.Open(ctx, v.Scope(next))
	if err != nil || restored.Snapshot["seq"] != snapshot["seq"] || restored.Participant != saved.Participant || allocator.count.Load() != 2 {
		t.Fatal(restored, err)
	}
	if err = h.s.Store.StopTask(ctx, turn.Caller, turn.Task); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.Save(ctx, saved, obj{"seq": 2}); !errors.Is(err, run.ErrAgentConflict) {
		t.Fatal(err)
	}
	if _, err = svc.Open(ctx, scope); !errors.Is(err, run.ErrAgentBinding) {
		t.Fatal(err)
	}
	if _, err = svc.Save(ctx, restored, obj{"seq": 3}); err != nil {
		t.Fatal(err)
	}
}

func (h *host) callbackTurn(config string) (domain.Turn, domain.AgentCaller) {
	h.t.Helper()
	ctx := h.t.Context()
	id, version := h.nativeApp(config)
	h.publishAgent(id, version, 1)
	turn := h.agentTurn("")
	v, err := h.s.Store.AgentVersion(ctx, turn)
	if err != nil {
		h.t.Fatal(err)
	}
	if err = h.s.Store.AdmitDirect(ctx, &turn, 2); err != nil {
		h.t.Fatal(err)
	}
	if _, err = h.s.Workflows.AgentSessions(&allocating{}).Open(ctx, v.Scope(turn)); err != nil {
		h.t.Fatal(err)
	}
	return turn, domain.AgentCaller{App: turn.App, Tenant: turn.Tenant, Role: turn.Role, User: turn.User, Origin: turn.Origin, Agent: id, Snapshot: version, Conversation: turn.Conversation}
}
func TestAgentCallbackOwner(t *testing.T) {
	h := newHost(t, greeting)
	ctx := t.Context()
	turn, c := h.callbackTurn(agentSoul)
	check := func(c domain.AgentCaller, want error) {
		t.Helper()
		a, err := h.s.Store.AgentAccess(ctx, c)
		if !errors.Is(err, want) || err == nil && (a.Message != turn.Message || a.Task != turn.Task || a.Owner != turn.Owner() || a.Participant == "" || a.Soul.Model.Model != "test-chat") {
			t.Fatal(err, want, a.Owner)
		}
	}
	check(c, nil)
	wrong := c
	wrong.App = uuid.NewString()
	check(wrong, domain.ErrAgentApp)
	wrong = c
	wrong.Tenant = uuid.NewString()
	check(wrong, domain.ErrAgentTenant)
	wrong = c
	wrong.User = uuid.NewString()
	check(wrong, run.ErrAgentBinding)
	wrong = c
	wrong.Snapshot = uuid.NewString()
	check(wrong, run.ErrAgentBinding)
	wrong = c
	wrong.Agent = uuid.NewString()
	check(wrong, run.ErrAgentBinding)
	wrong = c
	wrong.Conversation = uuid.NewString()
	check(wrong, run.ErrAgentBinding)
	wrong = c
	wrong.Node = "foreign"
	check(wrong, domain.ErrInvalid)
	wrong = c
	wrong.Role = "account"
	check(wrong, domain.ErrInvalid)
	next := h.agentTurn(turn.Conversation)
	if err := h.s.Store.AdmitDirect(ctx, &next, 2); err != nil {
		t.Fatal(err)
	}
	check(c, run.ErrAgentBinding)
	if err := h.s.Store.StopTask(ctx, turn.Caller, next.Task); err != nil {
		t.Fatal(err)
	}
	check(c, nil)
	if err := h.s.Store.StopTask(ctx, turn.Caller, turn.Task); err != nil {
		t.Fatal(err)
	}
	check(c, run.ErrAgentBinding)
}

func (h *host) callbackNode(config string) (domain.Turn, domain.AgentCaller) {
	h.t.Helper()
	ctx := h.t.Context()
	turn, err := h.s.Chatflow(ctx, h.req)
	if err != nil {
		h.t.Fatal(err)
	}
	job, ok, err := h.s.Workflows.Runs.Claim(ctx, turn.Run, time.Minute)
	if err != nil || !ok {
		h.t.Fatal(err)
	}
	o := job.Owner
	id, version, execution := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id) VALUES($1,$2,'Helper','','','roster','agent_app',$3)`, id, o.Tenant, version)
	h.exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES($1,$2,$3,1,$4)`, version, o.Tenant, id, config)
	h.publishAgent(id, version, 1)
	h.exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'agent','roster_agent',$4,$5,'{"workflow_prompt":"say hi"}','original')`, o.Tenant, o.App, o.Workflow, id, version)
	h.exec(`INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,"index",node_id,node_type,title,status,created_by_role,created_by)
 VALUES($1,$2,$3,$4,'workflow-run',$5,1,'agent','agent-v2','Agent','running','end_user',$6)`, execution, o.Tenant, o.App, o.Workflow, o.Run, o.User)
	scope := run.AgentScope{Owner: o, Node: "agent", Execution: execution, Continue: true, Generation: "frozen"}
	if _, err = h.s.Workflows.AgentSessions(&allocating{}).Open(ctx, scope); err != nil {
		h.t.Fatal(err)
	}
	return turn, domain.AgentCaller{App: o.App, Tenant: o.Tenant, User: o.User, Role: o.Role, Origin: turn.Origin, Conversation: o.Conversation, Workflow: o.Workflow, Run: o.Run, Node: "agent", Execution: execution, Agent: id, Snapshot: version}
}

func TestAgentCallbackNode(t *testing.T) {
	h := newHost(t, greeting)
	turn, c := h.callbackNode(agentSoul)
	check := func(c domain.AgentCaller, want error) {
		t.Helper()
		a, err := h.s.Store.AgentAccess(t.Context(), c)
		if !errors.Is(err, want) || err == nil && (a.Task != turn.Task || a.Message != turn.Message || a.Owner.Run != turn.Run) {
			t.Fatal(err, want, a.Owner)
		}
	}
	check(c, nil)
	wrong := c
	wrong.Run = uuid.NewString()
	check(wrong, run.ErrAgentBinding)
	wrong = c
	wrong.Execution = uuid.NewString()
	check(wrong, run.ErrAgentBinding)
	wrong = c
	wrong.Conversation = ""
	check(wrong, run.ErrAgentBinding)
	h.exec("UPDATE go_workflow_jobs SET available_at=now()-interval '2 minutes' WHERE run_id=$1", turn.Run)
	check(c, run.ErrAgentBinding)
	h.exec("UPDATE go_workflow_jobs SET available_at=now()+interval '2 minutes' WHERE run_id=$1", turn.Run)
	check(c, nil)
	h.exec("UPDATE workflow_node_executions SET status='succeeded' WHERE id=$1", c.Execution)
	check(c, run.ErrAgentBinding)
}
