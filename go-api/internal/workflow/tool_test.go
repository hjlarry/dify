package workflow_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/adapter"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestToolDispatchAndRecursion(t *testing.T) {
	const secret = "tool-credential"
	var runtimeCalls, invocations atomic.Int32
	d := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		args, _ := call.Body["data"].(engine.Fields)
		cred, _ := args["credentials"].(engine.Fields)
		switch call.Path {
		case "management/tool":
			tool := engine.Fields{"identity": engine.Fields{"name": "lookup"}, "has_runtime_parameters": true, "parameters": []any{
				engine.Fields{"name": "query", "type": "string", "required": true},
				engine.Fields{"name": "limit", "type": "string"},
				engine.Fields{"name": "key", "type": "secret-input"},
			}}
			decl := engine.Fields{"identity": engine.Fields{"name": "demo"}, "credentials_schema": []any{engine.Fields{"name": "api_key", "type": "secret-input", "required": true}}, "tools": []any{tool}}
			mock.Reply(w, engine.Fields{"provider": "demo", "plugin_id": "langgenius/demo", "plugin_unique_identifier": mock.Identifier, "declaration": decl})
		case "dispatch/tool/validate_credentials":
			mock.Send(w, engine.Fields{"result": cred["api_key"] == secret})
		case "dispatch/tool/get_runtime_parameters", "dispatch/tool/invoke":
			if call.Identifier != mock.Identifier || args["tool"] != "lookup" || cred["api_key"] != secret || call.Body["message_id"] != "msg" || call.Body["conversation_id"] != "conversation" {
				t.Error("unscoped tool request")
			}
			if call.Path == "dispatch/tool/get_runtime_parameters" {
				runtimeCalls.Add(1)
				mock.Send(w, engine.Fields{"parameters": []any{engine.Fields{"name": "limit", "type": "number"}, engine.Fields{"name": "enabled", "type": "boolean"}}})
				return
			}
			invocations.Add(1)
			params := args["tool_parameters"].(engine.Fields)
			if params["query"] != "Find item" || params["limit"] != float64(2) || params["enabled"] != false || params["key"] != "private" {
				t.Error("incorrect parameter binding")
			}
			for _, item := range []engine.Fields{
				{"type": "text", "message": engine.Fields{"text": "start"}},
				{"type": "variable", "message": engine.Fields{"variable_name": "note", "variable_value": "A", "stream": true}},
				{"type": "json", "message": engine.Fields{"json_object": engine.Fields{"score": 8}}},
				{"type": "variable", "message": engine.Fields{"variable_name": "note", "variable_value": "B", "stream": true}},
				{"type": "text", "message": engine.Fields{"text": "!"}},
			} {
				mock.Send(w, item)
			}
		default:
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: d.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 3 * time.Second})
	service, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	credential := c.JSON("POST", "workspaces/current/tool-provider/builtin/"+mock.Provider+"/add", engine.Fields{"type": "api-key", "credentials": engine.Fields{"api_key": secret}}, 200)["id"].(string)
	owner := domain.RunOwner{Tenant: c.Tenant, User: c.Account, Role: "account", App: "app", Workflow: "workflow", Run: "run", Mode: "advanced-chat", Conversation: "conversation"}
	builtin := usecase.BuiltinTools{Owner: owner, Message: "msg", Resolver: service, Client: client}
	plan, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},
	{"id":"job","data":{"type":"tool","provider_type":"builtin","provider_id":"demo","tool_name":"lookup","credential_id":"`+credential+`","tool_configurations":{"limit":9},"tool_parameters":{"query":{"type":"mixed","value":"Find {{#s.query#}}"},"key":{"type":"variable","value":["env","key"]},"limit":{"type":"constant","value":"2"},"enabled":"no"}}},
	{"id":"end","data":{"type":"end","outputs":[{"variable":"result","value_selector":["job","text"]},{"variable":"note","value_selector":["job","note"]},{"variable":"data","value_selector":["job","json"]}]}}],"edges":[{"source":"s","target":"job"},{"source":"job","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	rt := nodes.ToolRuntime{Resolve: builtin.Resolve}
	reg := engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "tool", Version: "1"}: nodes.Tool(rt), {Type: "end", Version: "1"}: nodes.End}
	pool := engine.NewPool()
	value, _ := engine.Typed(engine.Secret, "private")
	if err := pool.Set(engine.Selector{"env", "key"}, value); err != nil {
		t.Fatal(err)
	}
	if err := pool.Set(engine.Selector{"s", "query"}, "item"); err != nil {
		t.Fatal(err)
	}
	var chunks []string
	out, err := (engine.Engine{Registry: reg}).Run(t.Context(), plan, pool, func(ctx context.Context, e engine.Event) error {
		if e.Kind == engine.NodeRunStreamChunk {
			chunks = append(chunks, e.Chunk.Selector[1]+":"+e.Chunk.Text)
		}
		if e.NodeID == "job" {
			b, err := json.Marshal(e.Result)
			if err != nil || strings.Contains(string(b), "private") || strings.Contains(string(b), secret) {
				t.Error("unmasked tool secret", err)
			}
		}
		return nil
	})
	if err != nil || out.Outputs["result"] != "start!" || out.Outputs["note"] != "AB" || !slices.Equal(chunks, []string{"text:start", "note:A", "note:B", "text:!", "text:", "note:"}) {
		t.Fatal(out, err, chunks)
	}
	if out.Outputs["data"].([]any)[0].(engine.Fields)["score"] != int64(8) {
		t.Fatal(out.Outputs)
	}
	if _, err := builtin.Resolve(t.Context(), nodes.ToolSpec{Provider: "builtin", ID: "demo", Name: "lookup", Credential: uuid.NewString()}); err == nil {
		t.Fatal("replaced missing pinned credential")
	}
	if runtimeCalls.Load() != 1 || invocations.Load() != 1 {
		t.Fatal(runtimeCalls.Load(), invocations.Load())
	}

	nested, err := workflow.Compiler().Compile([]byte(`{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"w","data":{"type":"tool","provider_type":"workflow","provider_id":"source","tool_name":"loop"}}],"edges":[{"source":"s","target":"w"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	var loads atomic.Int32
	rt.Depth = 2
	rt.Workflow = func(_ context.Context, in engine.Invocation, spec nodes.ToolSpec, args engine.Fields) (nodes.WorkflowSource, error) {
		loads.Add(1)
		return nodes.WorkflowSource{ID: "published", Plan: nested, Registry: reg, Pool: engine.NewPool()}, nil
	}
	reg[engine.Key{Type: "tool", Version: "1"}] = nodes.Tool(rt)
	out, err = (engine.Engine{Registry: reg, Parallelism: 1}).Run(t.Context(), nested, nil, nil)
	if err == nil || out.Error != "Max workflow call depth 2 reached." || loads.Load() != 2 || invocations.Load() != 1 {
		t.Fatal(out, err, loads.Load())
	}
	n, _ := nested.Node("w")
	if _, err := rt.Resume(t.Context(), engine.Invocation{Node: n, Variables: pool}, "different-version"); err == nil {
		t.Fatal("rebound paused call to another workflow")
	}
}

func TestBundledToolGraph(t *testing.T) {
	owner := domain.RunOwner{Tenant: "workspace", User: "user", Role: "account", App: "app", Workflow: "workflow", Run: "run", Mode: "workflow"}
	tools := adapter.ToolProviders{Builtin: usecase.BuiltinTools{Owner: owner}}
	plan, err := workflow.Compiler().Compile([]byte(`{"nodes":[
        {"id":"s","data":{"type":"start"}},
        {"id":"local","data":{"type":"tool","tool_node_version":"2","provider_type":"builtin","provider_id":"time","tool_name":"localtime_to_timestamp","tool_parameters":{"localtime":{"type":"variable","value":["s","start"]}}}},
        {"id":"utc","data":{"type":"tool","tool_node_version":"2","provider_type":"builtin","provider_id":"time","tool_name":"timestamp_to_localtime","tool_parameters":{"timestamp":{"type":"variable","value":["local","text"]},"timezone":{"type":"constant","value":"UTC"}}}},
        {"id":"end","data":{"type":"end","outputs":[{"variable":"result","value_selector":["utc","text"]}]}}
    ],"edges":[{"source":"s","target":"local"},{"source":"local","target":"utc"},{"source":"utc","target":"end"}]}`), "")
	if err != nil {
		t.Fatal(err)
	}
	reg := engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "tool", Version: "1"}: nodes.Tool(nodes.ToolRuntime{Resolve: tools.Resolve}), {Type: "end", Version: "1"}: nodes.End}
	pool := engine.NewPool()
	if err := pool.Set(engine.Selector{"s", "start"}, "2024-01-02 21:00:00"); err != nil {
		t.Fatal(err)
	}
	chunks := []string{}
	out, err := (engine.Engine{Registry: reg}).Run(t.Context(), plan, pool, func(_ context.Context, e engine.Event) error {
		if e.Kind == engine.NodeRunStreamChunk && e.Chunk.Text != "" {
			chunks = append(chunks, e.Chunk.Text)
		}
		return nil
	})
	if err != nil || out.Outputs["result"] != "2024-01-02 13:00:00" || !slices.Equal(chunks, []string{"1704200400", "2024-01-02 13:00:00"}) {
		t.Fatal(out, err, chunks)
	}
}
