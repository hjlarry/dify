package workflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
)

func testPinnedTool(t *testing.T, store provider.ToolStore, db *pgxpool.Pool, tenant, user string) {
	ctx := t.Context()
	tool, app, v1, v2 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	const graph = `{"nodes":[{"id":"s","data":{"type":"start","variables":[{"variable":"count","type":"number","required":true},{"variable":"flag","type":"checkbox"}]}},
 {"id":"ask","data":{"type":"human-input","user_actions":[{"id":"confirm","title":"Confirm"}]}},
 {"id":"end","data":{"type":"end","outputs":[{"variable":"value","value_selector":["s","count"]},{"variable":"app","value_selector":["sys","app_id"]},{"variable":"who","value_selector":["sys","user_id"]},{"variable":"version","value_selector":["env","rev"]},{"variable":"flag","value_selector":["s","flag"]},{"variable":"extra","value_selector":["s","leak"]}]}}],
 "edges":[{"source":"s","target":"ask"},{"source":"ask","sourceHandle":"confirm","target":"end"}]}`
	pgtest.Exec(t, db, "INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES ($1,$2,$3,'App','workflow',true,true)", app, tenant, v2)
	for _, v := range []struct{ id, version string }{{v1, "old"}, {v2, "new"}} {
		pgtest.Exec(t, db, "INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at,environment_variables) VALUES ($1,$2,$3,$4,'workflow',$5,$6,'{}',now(),$7)", v.id, tenant, app, user, v.version, graph, `{"r":{"name":"rev","value_type":"string","value":"`+v.version+`"}}`)
	}
	pgtest.Exec(t, db, "INSERT INTO tool_workflow_providers(id,tenant_id,user_id,app_id,name,icon,description,version,parameter_configuration) VALUES ($1,$2,$3,$4,'child','','','old',$5)", tool, tenant, user, app, `[{"name":"count"},{"name":"flag"}]`)
	root, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"w","data":{"type":"tool","provider_type":"workflow","provider_id":"`+tool+`","tool_name":"child","tool_parameters":{"count":{"type":"variable","value":["s","n"]},"flag":"no","leak":"extra"}}},{"id":"end","data":{"type":"end","outputs":[{"variable":"value","value_selector":["w","value"]},{"variable":"version","value_selector":["w","version"]},{"variable":"app","value_selector":["w","app"]},{"variable":"who","value_selector":["w","who"]},{"variable":"flag","value_selector":["w","flag"]},{"variable":"extra","value_selector":["w","extra"]}]}}],"edges":[{"source":"s","target":"w"},{"source":"w","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	owner := domain.RunOwner{Tenant: tenant, App: "parent", Workflow: "parent-rev", Run: "run", User: user, Role: "end-user", Mode: "workflow"}
	prepare := func(lookup workflow.WorkflowLookup) *workflow.WorkflowTools {
		tools, err := workflow.LoadWorkflowTools(ctx, tenant, root, nil, lookup)
		if err != nil {
			t.Fatal(err)
		}
		return tools
	}
	tools := prepare(store.WorkflowTool)
	caller, _ := root.Node("w")
	ref := engine.WorkflowReference{App: app, Workflow: v1, Revision: "old"}
	if _, err := tools.GraphonSource(caller, ref); err != nil {
		t.Fatal(err)
	}
	ref.Workflow = v2
	if _, err := tools.GraphonSource(caller, ref); !errors.Is(err, engine.ErrCheckpoint) {
		t.Fatal("mixed workflow versions", err)
	}
	bindings, err := json.Marshal(tools.Bindings())
	if err != nil || strings.Contains(string(bindings), "value_type") || strings.Contains(string(bindings), "user_actions") {
		t.Fatal("persisted source graph", err)
	}
	pool, err := workflow.NewRunPool(ctx, root, workflow.Bootstrap{Tenant: tenant, System: engine.Fields{"app_id": "parent", "user_id": "external-user", "workflow_run_id": "run"}, Inputs: engine.Fields{"n": "42"}, Environment: `{"r":{"name":"rev","value_type":"string","value":"parent"}}`}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var session string
	runner := func(sources *workflow.WorkflowTools) engine.Engine {
		calls := workflow.WorkflowCalls{Tools: sources, Owner: owner, Registry: func(child domain.RunOwner, _ *engine.Plan) engine.Registry {
			if child.App != app || child.Workflow != v1 || child.User != user || child.Run != "run" {
				t.Error("lost child scope")
			}
			return engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "end", Version: "1"}: nodes.End, {Type: "human-input", Version: "1"}: nodes.HumanInput(func(_ context.Context, in engine.Invocation) (nodes.Form, error) {
				if in.Depth != 1 || in.Variables.ByPrefix("sys")["workflow_id"] != v1 || in.Variables.ByPrefix("sys")["workflow_run_id"] != "run" {
					return nodes.Form{}, errors.New("wrong runtime scope")
				}
				f := nodes.Form{ID: in.ID, NodeID: "ask", Status: "waiting"}
				if session == "" {
					session = in.ID
				} else if in.SessionID == session && in.ID == session {
					f.Status = "submitted"
					f.Action = "confirm"
				} else {
					return f, errors.New("restarted instead of resuming")
				}
				return f, nil
			})}
		}}
		rt := nodes.ToolRuntime{Depth: 3, Workflow: calls.Resolve}
		return engine.Engine{Registry: engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "end", Version: "1"}: nodes.End, {Type: "tool", Version: "1"}: nodes.Tool(rt)}, ResumeWorkflow: rt.Resume}
	}
	pgtest.Exec(t, db, "UPDATE tool_workflow_providers SET version='new' WHERE id=$1", tool)
	if fresh := prepare(store.WorkflowTool).Bindings()[tool]; fresh.Workflow != v2 {
		t.Fatal("fresh call should use rebound provider")
	}
	paused, err := runner(tools).Run(ctx, root, pool, nil)
	if err != nil || paused.Status != engine.Paused || session == "" {
		t.Fatal(paused, err)
	}
	var saved map[string]provider.WorkflowTool
	if err = json.Unmarshal(bindings, &saved); err != nil {
		t.Fatal(err)
	}
	pinned := repo.PinnedSources{Pool: db, Bindings: saved}
	if _, err = pinned.Lookup(ctx, uuid.NewString(), tool); !errors.Is(err, domain.ErrPause) {
		t.Fatal("rebound other tenant", err)
	}
	done, err := runner(prepare(pinned.Lookup)).Resume(ctx, root, paused.Checkpoint, nil)
	if err != nil || done.Outputs["value"] != int64(42) || done.Outputs["who"] != "external-user" || done.Outputs["version"] != "old" || done.Outputs["app"] != app || done.Outputs["flag"] != false || done.Outputs["extra"] != nil || pool.ByPrefix("sys")["app_id"] != "parent" || pool.ByPrefix("env")["rev"] != "parent" {
		t.Fatal(done, err)
	}
	pgtest.Exec(t, db, "DELETE FROM workflows WHERE id=$1", v1)
	if _, err = pinned.Lookup(ctx, tenant, tool); !errors.Is(err, domain.ErrPause) {
		t.Fatal("rebound removed source", err)
	}
}

func TestWorkflowDependencyCycle(t *testing.T) {
	graph := func(providerID string) string {
		return `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"n","data":{"type":"tool","provider_type":"workflow","provider_id":"` + providerID + `","tool_name":"` + providerID + `"}}],"edges":[{"source":"s","target":"n"}]}`
	}
	root, err := workflow.Compiler().Compile([]byte(graph("x")), "")
	if err != nil {
		t.Fatal(err)
	}
	load := map[string]int{}
	lookup := func(ctx context.Context, tenant, id string) (provider.WorkflowTool, error) {
		load[id]++
		if load[id] > 1 || tenant != "tenant" {
			return provider.WorkflowTool{}, errors.New("reloaded cycle or changed tenant")
		}
		return provider.WorkflowTool{App: id, Workflow: id + "-wf", Name: id, Version: "stable", Graph: graph(map[string]string{"x": "y", "y": "x"}[id]), Features: "{}", Environment: "{}", Parameters: "[]"}, nil
	}
	tools, err := workflow.LoadWorkflowTools(t.Context(), "tenant", root, engine.NewCache(workflow.Compiler(), 4), lookup)
	if err != nil || len(tools.Bindings()) != 2 || load["x"] != 1 || load["y"] != 1 {
		t.Fatal(load, err)
	}
	var registry func(domain.RunOwner, *engine.Plan) engine.Registry
	registry = func(owner domain.RunOwner, _ *engine.Plan) engine.Registry {
		calls := workflow.WorkflowCalls{Tools: tools, Owner: owner, Registry: registry}
		return engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "tool", Version: "1"}: nodes.Tool(nodes.ToolRuntime{Depth: 3, Workflow: calls.Resolve})}
	}
	owner := domain.RunOwner{App: "p", Workflow: "root", Run: "r", Tenant: "tenant", User: "u", Role: "account", Mode: "workflow"}
	out, err := (engine.Engine{Registry: registry(owner, root), Parallelism: 1}).Run(t.Context(), root, nil, nil)
	if err == nil || out.Error != "Max workflow call depth 3 reached." || out.TotalSteps != 8 {
		t.Fatal(out, err)
	}
	owner.Tenant = "foreign"
	if _, err = (engine.Engine{Registry: registry(owner, root)}).Run(t.Context(), root, nil, nil); err == nil {
		t.Fatal("cross-tenant source reuse")
	}
}
