package workflow_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	knowledge "github.com/langgenius/dify/go-api/internal/knowledge/domain"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/provider"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

const knowledgeAgentGraph = `{"nodes":[
 {"id":"s","data":{"type":"start"}},
 {"id":"kb","data":{"type":"knowledge-retrieval","query_variable_selector":["s","q"],"dataset_ids":["kb"],"retrieval_mode":"multiple","multiple_retrieval_config":{"top_k":2,"reranking_enable":false}}},
 {"id":"plugin","data":{"type":"agent","version":"2","agent_strategy_name":"react","agent_strategy_provider_name":"demo","agent_parameters":{"input":{"type":"mixed","value":"Evidence {{#kb.result#}}"}}}},
 {"id":"space","data":{"type":"knowledge-retrieval-v2","control_space_ids":["space"],"query_variable_selector":["plugin","text"],"top_n":1,"reranking_model":{"provider":"demo","model":"rank"}}},
 {"id":"native","data":{"type":"agent-v2","version":"2","agent_node_kind":"dify_agent","agent_task":"ignore me","agent_binding":{"agent_id":"untrusted"}}},
 {"id":"reply","data":{"type":"answer","answer":"Answer {{#native.text#}}!"}}
 ],"edges":[{"source":"s","target":"kb"},{"source":"kb","target":"plugin"},{"source":"plugin","target":"space"},{"source":"space","target":"native"},{"source":"native","target":"reply"}]}`

func TestKnowledgeAndAgentNodes(t *testing.T) {
	var owner domain.RunOwner
	var legacy, native, search, rerank, spaces atomic.Int32
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		switch call.Path {
		case "management/agent_strategy":
			decl := engine.Fields{"identity": engine.Fields{"name": "demo", "icon": "icon.svg"}, "strategies": []any{engine.Fields{"identity": engine.Fields{"name": "react"}, "parameters": []any{engine.Fields{"name": "input", "required": true, "type": "string"}}}}}
			mock.Reply(w, engine.Fields{"tenant_id": call.Tenant, "provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl, "meta": engine.Fields{"version": "0.0.2"}})
		case "dispatch/agent_strategy/invoke":
			legacy.Add(1)
			data, _ := json.Marshal(call.Body["data"])
			if !strings.Contains(string(data), "legacy evidence") || call.Tenant != owner.Tenant || call.Body["user_id"] != owner.User || call.Body["app_id"] != owner.App {
				t.Error("plugin scope or input lost")
			}
			mock.Send(w, engine.Fields{"type": "text", "message": engine.Fields{"text": "related topic"}})
		default:
			if !mock.Model(w, call) {
				t.Error(call.Path)
				http.NotFound(w, r)
			}
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: daemon.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second})
	service, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	c.JSON("POST", "workspaces/current/model-providers/"+mock.Provider+"/credentials", engine.Fields{"credentials": engine.Fields{"api_key": "synthetic-unit-secret", "endpoint": "test"}}, 201)
	owner = domain.RunOwner{Tenant: c.Tenant, App: uuid.NewString(), Workflow: uuid.NewString(), Run: uuid.NewString(), User: c.Account, Role: "account", Mode: "advanced-chat", Conversation: uuid.NewString()}
	agent, snap := uuid.NewString(), uuid.NewString()
	db := c.Storage.PG
	exec := func(query string, args ...any) { t.Helper(); pgtest.Exec(t, db, query, args...) }
	exec(`INSERT INTO apps(id,tenant_id,workflow_id,name,mode,enable_site,enable_api) VALUES ($1,$2,$3,'Bound','advanced-chat',true,true)`, owner.App, owner.Tenant, owner.Workflow)
	exec(`INSERT INTO workflows(id,tenant_id,app_id,created_by,type,version,graph,features,updated_at) VALUES ($1,$2,$3,$4,'chat','published',$5,'{}',now())`, owner.Workflow, owner.Tenant, owner.App, owner.User, knowledgeAgentGraph)
	exec(`INSERT INTO agents(id,tenant_id,name,description,role,scope,source,app_id,workflow_node_id) VALUES ($1,$2,'Helper','','','workflow_only','workflow_node',$3,'native')`, agent, owner.Tenant, owner.App)
	exec(`INSERT INTO agent_config_snapshots(id,tenant_id,agent_id,version,config_snapshot) VALUES ($1,$2,$3,1,'{"model":{"plugin_id":"langgenius/demo","model_provider":"demo","model":"test-chat"}}')`, snap, owner.Tenant, agent)
	exec(`INSERT INTO workflow_agent_node_bindings(tenant_id,app_id,workflow_id,node_id,binding_type,agent_id,current_snapshot_id,node_job_config,workflow_version) VALUES($1,$2,$3,'native','inline_agent',$4,$5,'{"workflow_prompt":"Summarize {{#space.result#}}"}','published')`, owner.Tenant, owner.App, owner.Workflow, agent, snap)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("backend token")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /execution-bindings":
			_, _ = fmt.Fprint(w, `{"binding_ref":"private-ref","workspace_ref":"private-workspace"}`)
		case "POST /runs":
			native.Add(1)
			var req domain.AgentRunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			b, _ := json.Marshal(req)
			if !strings.Contains(string(b), "wanted fact") || strings.Contains(string(b), "untrusted") || strings.Contains(string(b), "ignore me") || strings.Contains(string(b), "synthetic-unit-secret") || req.Metadata["agent_id"] != agent || req.Metadata["workflow_run_id"] != owner.Run {
				t.Error("native snapshot, authority or retrieval mismatch")
			}
			_, _ = fmt.Fprint(w, `{"run_id":"child","status":"running"}`)
		case "GET /runs/child/events/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, `id: 1-0
data: {"type":"pydantic_ai_event","run_id":"child","agent_message_delta":"first","data":{}}

id: 2-0
data: {"type":"pydantic_ai_event","run_id":"child","agent_message_delta":" second","data":{}}

id: 3-0
data: {"type":"run_succeeded","run_id":"child","data":{"session_snapshot":{"schema_version":2,"layers":{"history":{"state":"private-state"}}},"output":"first second","usage":{"prompt_tokens":3,"completion_tokens":2}}}

`)
		default:
			t.Error(r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	backend, err := adapter.NewAgentBackend(server.URL, "private", 3*time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer backend.Close()
	rt := nodes.Runtime{Owner: owner, Models: nodes.ModelRuntime{Resolve: usecase.BindModel(owner, service), Client: client}, Strategy: client, Native: nodes.NativeRuntime{Backend: backend, Sessions: usecase.AgentSessions{AgentSessionStore: repo.AgentSessions{Pool: db}, Allocator: backend}, InvokeFrom: "debugger"}}
	expected := knowledge.Caller{Tenant: owner.Tenant, App: owner.App, User: owner.User, Role: owner.Role, Workflow: owner.Workflow, Run: owner.Run}
	rt.Retrieval = nodes.RetrievalRuntime{
		Caller: knowledge.Caller{Tenant: "ignored"},
		Legacy: func(ctx context.Context, q knowledge.Search) (knowledge.Result, error) {
			search.Add(1)
			if q.Caller != expected || q.Query != "question" || !slices.Equal(q.Datasets, []string{"kb"}) || q.TopK != 2 {
				t.Error(q)
			}
			return knowledge.Result{Sources: []knowledge.Object{{"title": "FAQ", "content": "legacy evidence"}}, Usage: engine.Fields{"total_tokens": 2}}, nil
		},
		Space: func(ctx context.Context, q knowledge.SpaceQuery) (knowledge.SpaceResult, error) {
			spaces.Add(1)
			if q.Caller != expected || q.ControlSpace != "space" || q.Query != "related topic" {
				t.Error(q)
			}
			return knowledge.SpaceResult{Trace: "kfs", Mode: "deep", Items: []knowledge.SpaceItem{
				{Node: "a", Text: "lower relevance", Score: .85, Citation: engine.Fields{"document_title": "First"}},
				{Node: "b", Text: "wanted fact", Score: .2, Citation: engine.Fields{"document_title": "Second"}},
			}}, nil
		},
		Rerank: func(ctx context.Context, q knowledge.RerankRequest) (knowledge.Ranking, error) {
			rerank.Add(1)
			if q.Caller != expected || !slices.Equal(q.Documents, []string{"lower relevance", "wanted fact"}) || q.TopN != 1 || q.Model.Model != "rank" {
				t.Error(q)
			}
			return knowledge.Ranking{Model: *q.Model, Docs: []knowledge.Score{{Index: 1, Score: .97}}}, nil
		}}
	plan, err := workflow.Compiler().Compile([]byte(knowledgeAgentGraph), "")
	if err != nil {
		t.Fatal(err)
	}
	pool := engine.NewPool(plan.Namespaces()...)
	if err = pool.Set(engine.Selector{"s", "q"}, "question"); err != nil {
		t.Fatal(err)
	}
	e := rt.Engine()
	var chunks []string
	e.Visible = func(ctx context.Context, event engine.Event) error {
		if event.Chunk.Text != "" {
			chunks = append(chunks, event.Chunk.Text)
		}
		return nil
	}
	var callerID string
	out, err := e.Run(t.Context(), plan, pool, func(ctx context.Context, event engine.Event) error {
		if event.Kind == engine.NodeRunStarted && event.NodeID == "native" {
			callerID = event.InvocationID
			_, err := db.Exec(ctx, `INSERT INTO workflow_node_executions(id,tenant_id,app_id,workflow_id,triggered_from,workflow_run_id,"index",node_id,node_type,title,status,created_by_role,created_by)
 VALUES ($1,$2,$3,$4,'workflow-run',$5,5,'native','agent','Agent','running',$6,$7)`, callerID, owner.Tenant, owner.App, owner.Workflow, owner.Run, owner.Role, owner.User)
			return err
		}
		data, _ := json.Marshal(event)
		if strings.Contains(string(data), "private-") || strings.Contains(string(data), "synthetic-unit-secret") {
			t.Error("private data entered event")
		}
		return nil
	})
	if err != nil || out.Status != engine.Succeeded || out.Steps != 6 || out.Outputs["answer"] != "Answer first second!" || out.Usage.Total != 7 || !slices.Equal(chunks, []string{"Answer ", "first", " second", "!"}) {
		t.Fatal(err, out, chunks)
	}
	if search.Load() != 1 || spaces.Load() != 1 || rerank.Load() != 1 || legacy.Load() != 1 || native.Load() != 1 {
		t.Fatal("duplicate or missing dispatch")
	}
	var snapshot string
	err = db.QueryRow(t.Context(), `SELECT b.session_snapshot FROM agent_workspace_bindings b JOIN workflow_node_executions x ON x.agent_workspace_binding_id=b.id WHERE x.tenant_id=$1 AND x.id=$2`, owner.Tenant, callerID).Scan(&snapshot)
	if err != nil || !strings.Contains(snapshot, "private-state") {
		t.Fatal(err, snapshot)
	}
}
