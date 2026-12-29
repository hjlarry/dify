package workflow_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

func TestAgentResourceCollection(t *testing.T) {
	db := pgtest.Open(t)
	ctx := t.Context()
	tenant, app, agent := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, db, query, args...) }
	check := func(table string, want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n); err != nil || n != want {
			t.Fatalf("%s: got %d, want %d, err %v", table, n, want, err)
		}
	}
	ws := func(ref, status string) string {
		t.Helper()
		id := uuid.NewString()
		exec(`INSERT INTO agent_workspaces(id,tenant_id,app_id,owner_type,owner_id,owner_scope_key,backend_workspace_ref,status,active_guard)
            VALUES($1,$2,$3,'conversation',$4,'root',$5,$6::text,CASE WHEN $6::text='active' THEN 1 ELSE NULL END)`, id, tenant, app, uuid.NewString(), ref, status)
		return id
	}
	attach := func(workspace, ref, status string, sequence int) {
		t.Helper()
		exec(`INSERT INTO agent_workspace_bindings(id,tenant_id,app_id,workspace_id,agent_id,agent_config_version_id,agent_config_version_kind,backend_binding_ref,status,created_at)
          VALUES($1,$2,$3,$4,$5,$6,'snapshot',$7,$8,'2026-01-01'::timestamp+$9::integer*interval '1 second')`,
			uuid.NewString(), tenant, app, workspace, agent, uuid.NewString(), ref, status, sequence)
	}
	active := ws("shared", "active")
	attach(active, "old", "retired", 1)
	attach(active, "live", "active", 2)
	retired := ws("retired", "retired")
	attach(retired, "first", "retired", 1)
	attach(retired, "second", "retired", 2)
	for _, status := range []string{"active", "retired"} {
		exec(`INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref,status)VALUES($1,$2,$3,$4,$5)`, uuid.NewString(), tenant, agent, "home-"+status, status)
	}
	var fail atomic.Bool
	fail.Store(true)
	var mu sync.Mutex
	attempts := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&m) != nil {
			t.Error("invalid request")
			w.WriteHeader(400)
			return
		}
		key, _ := m["binding_ref"].(string)
		switch r.URL.Path {
		case "/execution-bindings/destroy":
			if key == "first" {
				if m["workspace_ref"] != "retired" || m["destroy_workspace"] != true {
					t.Error(m)
				}
			} else if m["workspace_ref"] != nil || m["destroy_workspace"] != false {
				t.Error(m)
			}
		case "/home-snapshots/delete":
			key, _ = m["snapshot_ref"].(string)
		default:
			t.Error(r.URL)
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		attempts[key]++
		mu.Unlock()
		if fail.Load() && key == "first" {
			w.WriteHeader(500)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	s := new(workflow.Service)
	s.Runs.Pool = db
	closeClient, err := s.ConnectAgent(server.URL, "test", time.Second, 2*time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient()

	var wg sync.WaitGroup
	var count, failures atomic.Int32
	for range 4 {
		wg.Go(func() {
			n, err := s.CollectAgentResources(ctx)
			count.Add(int32(n))
			if err != nil {
				if !errors.Is(err, domain.ErrAgentUnavailable) {
					t.Error(err)
				}
				failures.Add(1)
			}
		})
	}
	wg.Wait()
	if count.Load() != 2 || failures.Load() != 1 {
		t.Fatal(count.Load(), failures.Load())
	}
	verify := func(n int) {
		t.Helper()
		mu.Lock()
		defer mu.Unlock()
		if len(attempts) != 4 || attempts["old"] != 1 || attempts["home-retired"] != 1 || attempts["first"] != n || attempts["second"] != n {
			t.Fatal(attempts)
		}
	}
	verify(1)
	check("agent_workspaces", 2)
	check("agent_workspace_bindings", 3)
	check("agent_home_snapshots WHERE status='active'", 1)
	check("agent_home_snapshots", 1)
	check("go_agent_collection", 1)
	if n, err := s.CollectAgentResources(ctx); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	fail.Store(false)
	exec("UPDATE go_agent_collection SET available_at=now()")
	if n, err := s.CollectAgentResources(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	verify(2)
	check("agent_workspaces", 1)
	check("agent_workspace_bindings", 1)
	check("agent_workspace_bindings WHERE backend_binding_ref='live'", 1)
	check("go_agent_collection", 0)

	// An expired worker and a worker that destroyed an older reference
	// cannot erase the replacement binding, even with the same row ID.
	attach(active, "old-2", "retired", 3)
	if n, err := s.Runs.QueueAgentCollection(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	claim := func() domain.RetiredResources {
		t.Helper()
		job, ok, err := s.Runs.ClaimAgentCollection(ctx)
		if err != nil || !ok {
			t.Fatal(ok, err)
		}
		return job
	}
	old := claim()
	exec("UPDATE go_agent_collection SET available_at=now()")
	current := claim()
	if err = s.Runs.FinishAgentCollection(ctx, old); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	exec("UPDATE agent_workspace_bindings SET backend_binding_ref='new' WHERE backend_binding_ref='old-2'")
	if err = s.Runs.FinishAgentCollection(ctx, current); !errors.Is(err, domain.ErrRunConflict) {
		t.Fatal(err)
	}
	check("agent_workspace_bindings WHERE backend_binding_ref='new'", 1)
	check("go_agent_collection", 1)
	exec("UPDATE go_agent_collection SET available_at=now()")
	exec("UPDATE agent_workspaces SET status='retired',active_guard=NULL WHERE id=$1", active)
	if n, err := s.CollectAgentResources(ctx); !errors.Is(err, domain.ErrAgentBinding) || n != 0 {
		t.Fatal(n, err)
	}
	verify(2)
}
