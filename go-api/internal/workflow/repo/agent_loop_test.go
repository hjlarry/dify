package repo_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// Give each real allocation its own directory. A fresh binding or Home would
// lose the file, even if a history snapshot happened to be copied.
type loopFiles string

func (root loopFiles) Allocate(_ context.Context, r domain.AllocateAgentBinding) (domain.AgentAllocation, error) {
	if r.Existing != "" || r.HomeRef != "home-one" {
		return domain.AgentAllocation{}, errors.New("unexpected workspace or Home")
	}
	dir := filepath.Join(string(root), r.Workspace)
	if err := os.Mkdir(dir, 0700); err != nil {
		return domain.AgentAllocation{}, err
	}
	return domain.AgentAllocation{WorkspaceRef: r.Workspace, BindingRef: dir}, nil
}
func (loopFiles) Destroy(context.Context, domain.AgentAllocation, bool) error {
	return errors.New("unexpected discarded allocation")
}

// spec: agent-v2-workflow-execution/isolate-workflow-iteration-items
// spec: agent-v2-workflow-execution/reenter-a-workflow-agent-after-human-input
// spec: agent-v2-workflow-execution/reenter-a-workflow-agent-without-saved-history
func TestAgentLoopResumeWithNestedIterations(t *testing.T) {
	const graph = `{"nodes":[
	{"id":"s","data":{"type":"start"}},
	{"id":"repeat","data":{"type":"loop","loop_count":2,"start_node_id":"begin"}},
	{"id":"begin","data":{"type":"loop-start","loop_id":"repeat"}},
	{"id":"outer","data":{"type":"iteration","loop_id":"repeat","start_node_id":"first","iterator_selector":["s","items"],"output_selector":["inner","output"],"error_handle_mode":"terminated"}},
	{"id":"first","data":{"type":"iteration-start","iteration_id":"outer"}},
	{"id":"inner","data":{"type":"iteration","iteration_id":"outer","start_node_id":"second","is_parallel":true,"parallel_nums":2,"iterator_selector":["s","items"],"output_selector":["agent","text"],"error_handle_mode":"continue-on-error"}},
	{"id":"second","data":{"type":"iteration-start","iteration_id":"inner"}},
	{"id":"agent","data":{"type":"agent","version":"2","iteration_id":"inner","agent_node_kind":"dify_agent"}},
	{"id":"gate","data":{"type":"human-input","loop_id":"repeat"}},
	{"id":"end","data":{"type":"end"}}
	],"edges":[{"source":"s","target":"repeat"},{"source":"begin","target":"outer"},{"source":"first","target":"inner"},{"source":"second","target":"agent"},{"source":"outer","target":"gate"},{"source":"repeat","target":"end"}]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	runs := repo.Runs{Pool: pgtest.Open(t)}
	e := execution(t, runs)
	o := e.Owner
	exec := func(sql string, args ...any) { t.Helper(); pgtest.Exec(t, runs.Pool, sql, args...) }
	exec("UPDATE workflows SET graph=$2 WHERE id=$1", o.Workflow, graph)
	e.Definition.Graph = graph
	agent := uuid.NewString()
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source) VALUES ($1,$2,'Writer','','','roster','agent_app')`, agent, o.Tenant)
	publish := func(n int, label string) (string, string) {
		t.Helper()
		home, snapshot := uuid.NewString(), uuid.NewString()
		exec(`INSERT INTO agent_home_snapshots(id,tenant_id,agent_id,snapshot_ref) VALUES ($1,$2,$3,$4)`, home, o.Tenant, agent, "home-"+label)
		exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot,home_snapshot_id) VALUES ($1,$2,$3,$4,$5,$6)`, snapshot, o.Tenant, agent, n, `{"model":{"name":"`+label+`"}}`, home)
		exec(`INSERT INTO agent_config_revisions(id,tenant_id,agent_id,current_snapshot_id,revision,operation) VALUES (gen_random_uuid(),$1,$2,$3,$4,'publish_draft')`, o.Tenant, agent, snapshot, n)
		exec("UPDATE agents SET active_config_snapshot_id=$1 WHERE id=$2", snapshot, agent)
		return home, snapshot
	}
	home, version := publish(1, "one")
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version)
	VALUES ($1,$2,$3,'agent','roster_agent',$4,$5,'{"workflow_prompt":"Task"}','pinned')`, o.Tenant, o.App, o.Workflow, agent, version)
	j := dispatch(t, runs, e)
	root := t.TempDir()
	sessions := usecase.AgentSessions{AgentSessionStore: repo.AgentSessions{Pool: runs.Pool}, Allocator: loopFiles(root)}
	reg := engine.Registry{
		{Type: "start", Version: "1"}: func(context.Context, engine.Invocation, engine.Emit) (engine.Result, error) {
			return engine.Result{Outputs: engine.Fields{"items": []any{"left", "right"}}}, nil
		},
		{Type: "iteration", Version: "1"}: nodes.Iteration,
		{Type: "loop", Version: "1"}:      nodes.Loop,
		{Type: "end", Version: "1"}:       nodes.End,
		{Type: "human-input", Version: "1"}: func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			if in.Path()[0].Index == 0 && in.SessionID == "" {
				return engine.Result{Await: engine.Pause{SessionID: in.ID}}, nil
			}
			return engine.Result{Handle: "done"}, nil
		},
	}

	reg[engine.Key{Type: "agent", Version: "2"}] = func(ctx context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
		scope, err := nodes.NativeScope(o, in)
		path := in.Path()
		if err != nil || len(path) != 3 || scope.Branch == "" {
			return engine.Result{}, fmt.Errorf("invalid scope %v: %v", path, err)
		}
		session, err := sessions.Open(ctx, scope)
		if err != nil {
			return engine.Result{}, fmt.Errorf("open %v: %w", in.ID, err)
		}
		if session.SnapshotID != version || session.Home != home || !strings.Contains(session.Config, `"one"`) {
			return engine.Result{}, errors.New("version or Home changed")
		}
		round := path[0].Index
		item := fmt.Sprintf("%d/%d", path[1].Index, path[2].Index)
		name := filepath.Join(session.BackendRef, "progress")
		marker := item + ":" + session.Participant
		if round == 0 {
			if session.Snapshot != nil {
				return engine.Result{}, errors.New("history shared between items")
			}
			if err := os.WriteFile(name, []byte(marker), 0600); err != nil {
				return engine.Result{}, err
			}
			if item == "0/0" {
				return engine.Result{Process: session.Process()}, errors.New("model offline before first save")
			}
		} else {
			got, err := os.ReadFile(name)
			if err != nil || string(got) != marker {
				return engine.Result{}, fmt.Errorf("workspace changed for %s: %v", item, err)
			}
			if item == "0/0" {
				if session.Snapshot != nil || session.Previous != "" {
					return engine.Result{}, errors.New("unexpected history after failed first attempt")
				}
			} else if !strings.Contains(session.Previous, marker) {
				return engine.Result{}, fmt.Errorf("missing history for item %s", item)
			}
		}
		state := engine.Fields{"schema_version": 2, "layers": engine.Fields{"history": engine.Fields{"item": marker, "round": round}}}
		_, err = sessions.Save(ctx, session, state)
		return engine.Result{Process: session.Process(), Outputs: engine.Fields{"text": item}}, err
	}
	runner := engine.Engine{Registry: reg, RunID: o.Run, Parallelism: 4, ResumeLoop: nodes.ResumeLoop}
	history := usecase.NewHistory(runs, j, domain.Position{})
	out, err := runner.Run(ctx, p, engine.NewPool(), history.Observe)
	if err != nil || out.Status != engine.Paused {
		t.Fatalf("first round %s: %v", out.Status, err)
	}
	form, answer := newForm(o, "gate")
	pause, end := suspended(j, form)
	stored, err := usecase.EncodePause(o, pause.Pause, p, usecase.ResumeData{Checkpoint: out.Checkpoint})
	if err != nil {
		t.Fatal(err)
	}
	if err = runs.Suspend(ctx, j, pause, end); err != nil {
		t.Fatal(err)
	}
	dirs, err := os.ReadDir(root)
	if err != nil || len(dirs) != 4 {
		t.Fatal(len(dirs), err)
	}
	for _, dir := range dirs {
		checkRunWorkspace(t, runs, dir.Name(), false)
	}
	publish(2, "two")
	if err = runs.SubmitForm(ctx, answer, time.Hour); err != nil {
		t.Fatal(err)
	}
	next, ok, err := runs.Claim(ctx, o.Run, time.Minute)
	if err != nil || !ok || next.PauseID != pause.Pause.ID {
		t.Fatal(ok, err)
	}
	pos, err := runs.Position(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	resumed := usecase.NewHistory(runs, next, pos)
	row, err := runs.LoadPause(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	resume, err := usecase.DecodePause(o, row, p, stored)
	if err != nil {
		t.Fatal(err)
	}
	out, err = runner.Resume(ctx, p, resume.Checkpoint, resumed.Observe)
	if err != nil || out.Status != engine.PartialSucceeded {
		t.Fatalf("second round %s: %v", out.Status, err)
	}
	var saved, allocated int
	err = runs.Pool.QueryRow(ctx, `SELECT count(*) FILTER(WHERE b.session_snapshot::jsonb#>>'{layers,history,round}'='1'),count(*)
		FROM agent_workspace_bindings b JOIN agent_workspaces w ON w.id=b.workspace_id
		WHERE w.owner_id=$1 AND w.tenant_id=$2`, o.Run, o.Tenant).Scan(&saved, &allocated)
	if err != nil || saved != 4 || allocated != 4 {
		t.Fatalf("saved=%d allocated=%d: %v", saved, allocated, err)
	}
	if err = runs.Finish(ctx, next, endOf(next, "partial-succeeded")); err != nil {
		t.Fatal(err)
	}
	for _, dir := range dirs {
		checkRunWorkspace(t, runs, dir.Name(), true)
	}
}
