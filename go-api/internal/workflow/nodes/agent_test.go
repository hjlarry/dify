package nodes_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

type strategyFixture struct {
	version string
	calls   []provider.AgentRequest
	failure error
}

func (s *strategyFixture) AgentStrategy(_ context.Context, tenant string, id provider.ID, name string) (provider.AgentStrategy, error) {
	return provider.AgentStrategy{ID: id, Tenant: tenant, Name: name, Identifier: id.Plugin + ":1.0.0", MetaVersion: s.version, Parameters: []provider.StrategyParameter{
		{Name: "query", Type: "string", Required: true}, {Name: "secret", Type: "secret-input"},
		{Name: "opts", Type: "any"}, {Name: "model", Type: "model-selector"}, {Name: "tools", Type: "array[tools]"},
		{Name: "count", Type: "number", Default: "3"}, {Name: "enabled", Type: "boolean", Default: true},
	}}, nil
}
func (s *strategyFixture) InvokeAgent(_ context.Context, req provider.AgentRequest, emit func(provider.ToolMessage) error) error {
	s.calls = append(s.calls, req)
	for _, m := range []provider.ToolMessage{
		{Type: "text", Message: engine.Fields{"text": "<think><think>a<think>b"}},
		{Type: "log", Message: engine.Fields{"id": "m", "label": "Search", "status": "start", "parent_id": "parent"}},
		{Type: "log", Message: engine.Fields{"id": "m", "label": "Search", "status": "success", "data": engine.Fields{"count": 3}}},
		{Type: "text", Message: engine.Fields{"text": "answer"}},
		{Type: "variable", Message: engine.Fields{"variable_name": "summary", "variable_value": "a", "stream": true}},
		{Type: "variable", Message: engine.Fields{"variable_name": "summary", "variable_value": "b", "stream": true}},
		{Type: "json", Message: engine.Fields{"json_object": engine.Fields{"answer": 1, "execution_metadata": engine.Fields{"total_tokens": 9, "total_price": "0.3", "currency": "USD"}}}},
		{Type: "blob", Message: engine.Fields{"blob": []byte("image")}, Meta: engine.Fields{"filename": "agent.png", "mime_type": "image/png"}},
	} {
		if err := emit(m); err != nil {
			return err
		}
	}
	return s.failure
}

func agentNode(t *testing.T, settings string) engine.Node {
	t.Helper()
	graph := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"a","data":{"type":"agent","title":"agent",` + settings + `}}],"edges":[{"source":"s","target":"a"}]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	n, _ := p.Node("a")
	return n
}

func agentOwner() domain.RunOwner {
	return domain.RunOwner{Tenant: "tenant", User: "caller", App: "app", Workflow: "wf", Run: "run", Mode: "workflow", Role: "account"}
}

func TestAgentStrategyParameters(t *testing.T) {
	pool := engine.NewPool()
	private, _ := engine.Typed(engine.Secret, "synthetic-secret")
	value := "a\"b\\c\n中文"
	if pool.Set(engine.Selector{"sys", "query"}, value) != nil || pool.Set(engine.Selector{"env", "key"}, private) != nil {
		t.Fatal("fixture")
	}
	model := modelFixture{schema: engine.Fields{"features": []any{"tool-call", "structured-output"}, "parameter_rules": []any{engine.Fields{"name": "temperature", "default": 0.1}}}}
	rt := model.runtime()
	rt.History = func(_ context.Context, m provider.Model, limit int) ([]nodes.Turn, error) {
		if limit != 1 || m.Tenant != "tenant" {
			t.Fatal("invalid memory scope")
		}
		return []nodes.Turn{{User: "skip"}, {User: "hi", Assistant: "hello"}}, nil
	}
	const config = `"version":"2","agent_strategy_provider_name":"demo","agent_strategy_name":"react","memory":{"window":{"size":1}},"agent_parameters":{
 "query":{"type":"mixed","value":"{{#sys.query#}}"},"secret":{"type":"variable","value":["env","key"]},
 "opts":{"type":"constant","value":{"test":"x{{#sys.query#}}","nested":["sys.query","{{#env.key#}}"]}},
 "enabled":{"type":"constant","value":false},"model":{"type":"constant","value":{"model":"chat","provider":"openai","mode":"chat","model_type":"llm","credentials":"forged"}},
 "tools":{"type":"constant","value":[
 {"enabled":false,"type":"builtin","provider_name":"off","tool_name":"bad"},
 {"enabled":true,"type":"builtin","provider_name":"demo","credential_id":"credential","tool_name":"lookup","schemas":[{"type":"forged"}],"settings":{"limit":{"value":"4"}},"parameters":{"q":{"auto":0,"value":{"type":"variable","value":["sys","query"]}},"auto":{"auto":1}}},
 {"enabled":true,"type":"mcp","provider_name":"server","tool_name":"fetch"}]},
 "removed":{"type":"constant","value":"ignored"}}`
	n := agentNode(t, config)
	if n.Version != "1" || n.StoredVersion != "2" {
		t.Fatal(n)
	}
	files := &modelFileStore{}
	available := nodes.ToolRuntime{Files: files, Resolve: func(_ context.Context, spec nodes.ToolSpec) (nodes.ToolBinding, error) {
		if spec.ID == "off" {
			t.Fatal("disabled tool")
		}
		return nodes.ToolBinding{Parameters: map[string]nodes.ToolParameter{"q": {Type: "string"}, "limit": {Type: "number"}, "auto": {Type: "string"}}, Declaration: engine.Fields{"credentials": "never-serialize", "identity": engine.Fields{"name": spec.Name}}}, nil
	}}
	for _, version := range []string{"0.0.1", "0.0.2"} {
		client := &strategyFixture{version: version}
		fn := nodes.Agent(nodes.AgentRuntime{Owner: agentOwner(), Models: rt, Tools: available, Client: client})
		var chunks []engine.Chunk
		emit := func(chunk engine.Chunk) error { chunks = append(chunks, chunk); return nil }
		out, err := fn(t.Context(), engine.Invocation{Node: n, ID: "execution", Variables: pool}, emit)
		if err != nil || len(client.calls) != 1 {
			t.Fatal(err)
		}
		req := client.calls[0]
		p := req.Parameters
		if p["query"] != value || p["enabled"] != false || p["secret"] != "synthetic-secret" || p["count"] != int64(3) || p["removed"] != nil || req.ToolCredentials["langgenius/demo/demo"] != "credential" {
			t.Fatal(p)
		}
		opts := p["opts"].(engine.Fields)
		if opts["test"] != "x"+value || opts["nested"].([]any)[0] != "sys.query" || opts["nested"].([]any)[1] != "synthetic-secret" {
			t.Fatal(opts)
		}
		cfg := p["model"].(engine.Fields)
		if cfg["completion_params"].(engine.Fields)["temperature"] != .1 || len(cfg["history_prompt_messages"].([]provider.Object)) != 2 || !slices.Equal(cfg["entity"].(engine.Fields)["features"].([]string), []string{"tool-call"}) {
			t.Fatal(cfg)
		}
		tools := p["tools"].([]any)
		if len(tools) != map[string]int{"0.0.1": 1, "0.0.2": 2}[version] {
			t.Fatal(tools)
		}
		manual := tools[0].(engine.Fields)["runtime_parameters"].(engine.Fields)
		if manual["q"] != value || manual["limit"] != int64(4) || len(manual) != 2 {
			t.Fatal(manual)
		}
		b, _ := json.Marshal(p)
		if strings.Contains(string(b), "forged") || strings.Contains(string(b), "never-serialize") {
			t.Fatal("untrusted schema")
		}
		public, _ := json.Marshal(out)
		if strings.Contains(string(public), "synthetic-secret") {
			t.Fatal("secret in node logs")
		}
		logs := out.Outputs["json"].([]any)
		if len(logs) != 2 || logs[0].(engine.Fields)["status"] != "success" || logs[0].(engine.Fields)["parent_id"] != "parent" || logs[1].(engine.Fields)["execution_metadata"] != nil || out.Usage.Total != 9 || out.Metadata["total_price"] != "0.3" || out.Outputs["summary"] != "ab" || out.Outputs["text"] != "<think>a</think><think>b</think>answer" || len(out.Outputs["files"].(engine.Value).Raw().([]any)) != 1 {
			t.Fatal(out)
		}
		if chunks[2].AgentLog["node_execution_id"] != "execution" || chunks[3].AgentLog["status"] != "success" || !chunks[len(chunks)-1].Final {
			t.Fatal(chunks)
		}
		client.failure = errors.New("connection closed")
		_, err = fn(t.Context(), engine.Invocation{Node: n, ID: "execution", Variables: pool}, emit)
		var failure *engine.NodeError
		if !errors.As(err, &failure) || !failure.Uncertain {
			t.Fatal(err)
		}
	}
}
