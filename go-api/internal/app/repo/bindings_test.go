package repo_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
)

func TestWorkflowAgentReleaseLifecycle(t *testing.T) {
	store, s := fixture(t)
	ctx := t.Context()
	var err error
	s.App, err = store.Create(ctx, s, domain.Metadata{Mode: "advanced-chat", Name: "Bound"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	agent, snap1, snap2 := uuid.NewString(), uuid.NewString(), uuid.NewString()
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, store.Pool, query, args...) }
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,active_config_snapshot_id)
       VALUES($1,$2,'Helper','','','roster','agent_app',$3)`, agent, s.Tenant, snap1)
	for i, id := range []string{snap1, snap2} {
		exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot)
        VALUES($1,$2,$3,$4,'{"model":{"plugin_id":"langgenius/test","model_provider":"test","model":"chat"}}')`, id, s.Tenant, agent, i+1)
	}
	release := func(n int, snapshot string) {
		exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation)
        VALUES($1,$2,$3,$4,$5,'publish_draft')`, uuid.NewString(), s.Tenant, agent, snapshot, n)
		exec(`UPDATE agents SET active_config_snapshot_id=$1 WHERE id=$2`, snapshot, agent)
	}
	draft := func(hash *string, opts string) domain.Draft {
		raw := fmt.Sprintf(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"a","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent",
    "agent_binding":{"binding_type":"roster_agent","agent_id":"%s","current_snapshot_id":"%s"},
    "agent_task":"{{#s.input#}} {{#sys.query#}} {{#s.input#}}","agent_session_generation":"client-supplied"%s
  }}],"edges":[{"source":"s","target":"a"}],"viewport":{"x":9007199254740993}}`, agent, snap2, opts)
		return domain.Draft{Graph: json.RawMessage(raw), Hash: hash, Features: json.RawMessage("{}")}
	}
	publish := func() (domain.Change, error) { return store.Publish(ctx, s, domain.Mark{}, domain.PublishPolicy{}) }
	if _, err := store.SaveDraft(ctx, s, draft(nil, "")); err == nil {
		t.Fatal("unpublished app-backed Agent accepted")
	}
	release(1, snap1)
	initial, err := store.SaveDraft(ctx, s, draft(nil, ""))
	if err != nil {
		t.Fatal(err)
	}
	check := func(change domain.Change, snapshot string, enabled bool) string {
		t.Helper()
		var raw, job, ptr string
		err := store.Pool.QueryRow(ctx, `SELECT w.graph,b.node_job_config,b.current_snapshot_id::text FROM workflows w
   JOIN workflow_agent_node_bindings b ON b.workflow_id=w.id AND b.workflow_version=w.version
   WHERE w.id=$1 AND b.node_id='a' AND b.tenant_id=$2 AND b.app_id=$3`, change.ID, s.Tenant, s.App).Scan(&raw, &job, &ptr)
		if err != nil || ptr != snapshot || strings.Contains(raw, "client-supplied") || !strings.Contains(raw, "9007199254740993") {
			t.Fatal("incorrect snapshot or graph", ptr, snapshot, err, raw)
		}
		var cfg struct {
			Generation string `json:"session_generation"`
			Continue   bool   `json:"continue_agent_session"`
			Refs       []struct {
				Selector []string `json:"selector"`
			} `json:"previous_node_output_refs"`
		}
		if err := json.Unmarshal([]byte(job), &cfg); err != nil || uuid.Validate(cfg.Generation) != nil || cfg.Continue != enabled || !strings.Contains(raw, cfg.Generation) || len(cfg.Refs) != 1 || strings.Join(cfg.Refs[0].Selector, ".") != "s.input" {
			t.Fatal(err, job)
		}
		hash, err := domain.GraphHash([]byte(raw))
		if err != nil || hash != change.Hash {
			t.Fatal(hash, change, err)
		}
		return cfg.Generation
	}
	generation := check(initial, snap1, true)
	first, err := publish()
	if err != nil || check(first, snap1, true) != generation {
		t.Fatal(err)
	}
	same, err := store.SaveDraft(ctx, s, draft(&initial.Hash, ""))
	if err != nil || check(same, snap1, true) != generation {
		t.Fatal("session reset on ordinary save", err)
	}
	if _, err := store.SaveDraft(ctx, s, draft(&same.Hash, `,"continue_agent_session":0`)); err == nil {
		t.Fatal("accepted non-boolean")
	}
	if _, err := store.SaveDraft(ctx, s, draft(&same.Hash, `,"agent_output_routes":{"enabled":true,"routes":[]}`)); err == nil {
		t.Fatal("accepted incomplete routes")
	}
	var wg sync.WaitGroup
	var stale atomic.Int32
	successes := make(chan domain.Change, 8)
	for range 8 {
		wg.Go(func() {
			c, err := store.SaveDraft(ctx, s, draft(&same.Hash, `,"continue_agent_session":false`))
			if err == nil {
				successes <- c
			} else if errors.Is(err, domain.ErrDraftStale) {
				stale.Add(1)
			} else {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if stale.Load() != 7 || len(successes) != 1 {
		t.Fatal(stale.Load(), len(successes))
	}
	edited := <-successes
	nextGeneration := check(edited, snap1, false)
	if nextGeneration == generation {
		t.Fatal("session was reused after mode change")
	}
	release(2, snap2)
	second, err := publish()
	if err != nil || check(second, snap2, false) != nextGeneration || check(first, snap1, true) != generation {
		t.Fatal("publication did not freeze the active release", err)
	}
	exec("UPDATE agents SET status='archived' WHERE id=$1", agent)
	retained, err := store.SaveDraft(ctx, s, draft(&edited.Hash, ""))
	if err != nil || check(retained, snap1, false) != nextGeneration {
		t.Fatal("lost unavailable draft", err)
	}
	if _, err := publish(); err == nil {
		t.Fatal("published unavailable agent")
	}
	if _, err := store.Restore(ctx, s, first.ID); err == nil {
		t.Fatal("restored unavailable agent")
	}
	exec("UPDATE agents SET status='active' WHERE id=$1", agent)
	restored, err := store.Restore(ctx, s, first.ID)
	if err != nil || check(restored, snap1, true) != generation {
		t.Fatal("restored snapshot mismatch", err)
	}
	_, err = store.SaveDraft(ctx, s, domain.Draft{Graph: json.RawMessage(`{"nodes":[{"id":"s","data":{"type":"start"}}],"edges":[]}`), Features: json.RawMessage("{}"), Hash: &restored.Hash})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := store.Pool.QueryRow(ctx, "SELECT count(*) FROM workflow_agent_node_bindings WHERE app_id=$1", s.App).Scan(&count); err != nil || count != 2 {
		t.Fatal("stale draft or deleted history", err, count)
	}
}
