package repo_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func agentExecution(t *testing.T, pool *pgxpool.Pool, o domain.RunOwner) domain.AgentScope {
	t.Helper()
	scope := domain.AgentScope{Owner: o, Node: "agent", Execution: uuid.NewString(), Continue: true, Generation: "frozen"}
	pgtest.Exec(t, pool, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,"index",node_id,node_type,title,status,created_by_role,created_by,process_data)
 VALUES ($1,$2,$3,$4,'workflow-run',$5,2,'agent','agent','Agent','running',$6,$7,'{"retained":true}')`, scope.Execution, o.Tenant, o.App, o.Workflow, o.Run, o.Role, o.User)
	return scope
}

func TestAgentSessionPersistence(t *testing.T) {
	db := pgtest.Open(t)
	o := domain.RunOwner{Tenant: uuid.NewString(), App: uuid.NewString(), Workflow: uuid.NewString(), Run: uuid.NewString(), User: uuid.NewString(), Role: "account", Mode: "advanced-chat", Conversation: uuid.NewString()}
	ctx := t.Context()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, db, query, args...) }
	exec(`INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES ($1,$2,$3,'Chat','advanced-chat',true,true)`, o.App, o.Tenant, o.Workflow)
	exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'chat','published','{}','{}',now())`, o.Workflow, o.Tenant, o.App, o.User)
	agent, home, snap1, snap2 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id) VALUES($1,$2,'Helper','','','roster','agent_app',$3)`, agent, o.Tenant, snap1)
	exec(`INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref) VALUES ($1,$2,$3,'home-ref')`, home, o.Tenant, agent)
	for i, id := range []string{snap1, snap2} {
		exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot,home_snapshot_id) VALUES($1,$2,$3,$4,'{"model":{"name":"chat","provider":"test"}}',$5)`, id, o.Tenant, agent, i+1, home)
	}
	release := func(snapshot string, n int) {
		exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES ($1,$2,$3,$4,$5,'publish_draft')`, uuid.NewString(), o.Tenant, agent, snapshot, n)
		exec(`UPDATE agents SET active_config_snapshot_id=$1 WHERE id=$2`, snapshot, agent)
	}
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version)
 VALUES($1,$2,$3,'agent','roster_agent',$4,$5,'{"workflow_prompt":"do this"}','published')`, o.Tenant, o.App, o.Workflow, agent, snap1)
	var allocated, destroyed atomic.Int32
	var change atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer private" {
			t.Error("private request")
		}
		switch r.URL.Path {
		case "/execution-bindings":
			var req domain.AllocateAgentBinding
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Tenant != o.Tenant || req.Agent != agent || req.HomeRef != "home-ref" || req.Binding == "" || req.Workspace == "" {
				t.Error(req)
			}
			allocated.Add(1)
			if change.Swap(false) {
				if _, err := db.Exec(r.Context(), "UPDATE agents SET active_config_snapshot_id=$1 WHERE id=$2", snap1, agent); err != nil {
					t.Error(err)
				}
			}
			ref := req.Existing
			if ref == "" {
				ref = "workspace-" + req.Workspace
			}
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(domain.AgentAllocation{BindingRef: "private-" + req.Binding, WorkspaceRef: ref})
		case "/execution-bindings/destroy":
			var req map[string]any
			if json.NewDecoder(r.Body).Decode(&req) != nil || req["destroy_workspace"] != true || req["binding_ref"] == nil || req["workspace_ref"] == nil {
				t.Error(req)
			}
			destroyed.Add(1)
			w.WriteHeader(204)
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	client, err := adapter.NewAgentBackend(server.URL, "private", 2*time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	store := usecase.AgentSessions{AgentSessionStore: repo.AgentSessions{Pool: db}, Allocator: client}
	first := agentExecution(t, db, o)
	denied := func(scope domain.AgentScope) {
		t.Helper()
		if _, err := store.Open(ctx, scope); !errors.Is(err, domain.ErrAgentBinding) {
			t.Fatal("expected denied", err)
		}
	}
	denied(first)
	release(snap1, 1)
	other := first
	other.Owner.Tenant = uuid.NewString()
	denied(other)
	other = first
	other.Owner.User = uuid.NewString()
	denied(other)
	if allocated.Load() != 0 {
		t.Fatal(allocated.Load())
	}
	s, err := store.Open(ctx, first)
	if err != nil || s.SnapshotID != snap1 || s.BackendRef != "private-"+s.Participant || s.Home != home || s.Snapshot != nil {
		t.Fatal(s, err)
	}
	var process string
	if err := db.QueryRow(ctx, "SELECT process_data FROM workflow_node_executions WHERE id=$1", first.Execution).Scan(&process); err != nil || strings.Contains(process, "private-") || !strings.Contains(process, s.Binding) || !strings.Contains(process, `"retained":true`) {
		t.Fatal(process, err)
	}
	other = first
	other.Generation = "changed"
	denied(other)
	state := map[string]any{"schema_version": 2, "layers": map[string]any{"history": map[string]any{"calls": 1}}}
	saved, err := store.Save(ctx, s, state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Save(ctx, s, state); !errors.Is(err, domain.ErrAgentConflict) {
		t.Fatal("stale writer", err)
	}
	release(snap2, 2)
	nextOwner := o
	nextOwner.Run = uuid.NewString()
	next := agentExecution(t, db, nextOwner)
	for _, scope := range []domain.AgentScope{first, next} {
		again, err := store.Open(ctx, scope)
		if err != nil || again.Participant != s.Participant || again.SnapshotID != snap1 || again.Previous != saved.Previous || again.Snapshot["layers"] == nil || allocated.Load() != 1 {
			t.Fatal(again, err)
		}
	}
	var wins, stale atomic.Int32
	var group sync.WaitGroup
	for i := range 5 {
		group.Go(func() {
			_, err := store.Save(ctx, saved, map[string]any{"schema_version": 2, "layers": map[string]any{"history": map[string]any{"revision": i + 2}}})
			if errors.Is(err, domain.ErrAgentConflict) {
				stale.Add(1)
			} else if err != nil {
				t.Error(err)
			} else {
				wins.Add(1)
			}
		})
	}
	group.Wait()
	if wins.Load() != 1 || stale.Load() != 4 {
		t.Fatal(wins.Load(), stale.Load())
	}
	private := agentExecution(t, db, nextOwner)
	private.Continue = false
	separate, err := store.Open(ctx, private)
	if err != nil || separate.Participant == s.Participant || separate.SnapshotID != snap2 || separate.Previous != "" {
		t.Fatal(separate, err)
	}
	tool := agentExecution(t, db, nextOwner)
	tool.ToolInvocation = uuid.NewString()
	one, err := store.Open(ctx, tool)
	if err != nil {
		t.Fatal(err)
	}
	another := agentExecution(t, db, nextOwner)
	another.ToolInvocation = tool.ToolInvocation
	two, err := store.Open(ctx, another)
	if err != nil || one.Participant == two.Participant || one.Workspace != two.Workspace {
		t.Fatal(one, two, err)
	}
	revision := agentExecution(t, db, nextOwner)
	revision.Generation = "new"
	change.Store(true)
	if _, err = store.Open(ctx, revision); !errors.Is(err, domain.ErrAgentConflict) || destroyed.Load() != 1 {
		t.Fatal("stale allocation", err, destroyed.Load())
	}
	exec("UPDATE agent_home_snapshots SET status='retired' WHERE id=$1", home)
	denied(revision)
	exec("UPDATE agent_workspace_bindings SET status='retired' WHERE id=$1", s.Participant)
	denied(first)
	if _, err = store.Save(ctx, saved, state); !errors.Is(err, domain.ErrAgentConflict) {
		t.Fatal(err)
	}
	exec("UPDATE agents SET status='archived' WHERE id=$1", agent)
	denied(private)

}
