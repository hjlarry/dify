package workflow_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/consoletest"
	"github.com/langgenius/dify/go-api/internal/platform/config"
	"github.com/langgenius/dify/go-api/internal/provider"
	mock "github.com/langgenius/dify/go-api/internal/provider/plugintest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestCoreNodesAndStreaming(t *testing.T) {
	daemon := mock.New(t, func(w http.ResponseWriter, r *http.Request, call mock.Call) {
		if !mock.Model(w, call) {
			t.Error(call.Path)
			http.NotFound(w, r)
		}
	})
	c := consoletest.New(t, config.Config{PluginDaemonURL: daemon.URL, PluginDaemonKey: mock.Key, PluginDaemonTimeout: 5 * time.Second})
	store, client, err := provider.Register(c.Mux, c.Storage, c.Auth, c.Required)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	c.Start()
	c.Login()
	c.JSON("POST", "workspaces/current/model-providers/"+mock.Provider+"/credentials", engine.Fields{"credentials": engine.Fields{"api_key": "synthetic-unit-secret", "endpoint": "test"}}, 201)
	owner := domain.RunOwner{Tenant: c.Tenant, User: uuid.NewString(), Role: "end-user", App: uuid.NewString(), Workflow: uuid.NewString(), Run: uuid.NewString(), Mode: "advanced-chat", Conversation: uuid.NewString()}
	graph := `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"m","data":{"type":"llm","model":{"name":"test-chat","provider":"demo","mode":"chat","credentials":{"api_key":"injected"}},"prompt_template":[{"role":"user","text":"Say {{#s.item#}}"}]}},{"id":"a","data":{"type":"answer","answer":"Reply {{#m.text#}}!"}}],"edges":[{"source":"s","target":"m"},{"source":"m","target":"a"}]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	pool := engine.NewPool()
	if err := pool.Set(engine.Selector{"s", "item"}, "hi"); err != nil {
		t.Fatal(err)
	}
	var chunks []string
	var raw []engine.Event
	run := engine.Engine{RunID: owner.Run, Registry: engine.Registry{
		{Type: "start", Version: "1"}:  nodes.Start,
		{Type: "llm", Version: "1"}:    nodes.LLM(nodes.ModelRuntime{Resolve: usecase.BindModel(owner, store), Client: client}),
		{Type: "answer", Version: "1"}: nodes.Answer,
	}, Visible: func(_ context.Context, e engine.Event) error {
		if e.Chunk.Text != "" {
			chunks = append(chunks, e.Chunk.Text)
		}
		return nil
	}}
	out, err := run.Run(t.Context(), p, pool, func(_ context.Context, e engine.Event) error { raw = append(raw, e); return nil })
	if err != nil || out.Status != engine.Succeeded || out.Outputs["answer"] != "Reply hello world!" || out.Steps != 3 || out.Usage != (engine.Usage{Prompt: 5, Completion: 2, Total: 7}) || !slices.Equal(chunks, []string{"Reply ", "hello", " world", "!"}) {
		t.Fatal(out, err, chunks)
	}
	b, err := json.Marshal(raw)
	if err != nil || strings.Contains(string(b), "synthetic-unit-secret") || strings.Contains(string(b), "injected") {
		t.Fatal("invalid or sensitive event payload", err)
	}
	invocations := 0
	for _, call := range daemon.Calls() {
		if call.Path != "dispatch/llm/invoke" {
			continue
		}
		invocations++
		data := call.Body["data"].(engine.Fields)
		if call.Tenant != owner.Tenant || call.Body["user_id"] != owner.User || call.Body["app_id"] != owner.App || call.Identifier != mock.Identifier || data["credentials"].(engine.Fields)["api_key"] != "synthetic-unit-secret" || data["prompt_messages"].([]any)[0].(engine.Fields)["content"] != "Say hi" {
			t.Fatal("incorrect dispatch scope, credentials or template")
		}
	}
	if invocations != 1 {
		t.Fatal(invocations)
	}
	owner.Tenant = uuid.NewString()
	run.Registry[engine.Key{Type: "llm", Version: "1"}] = nodes.LLM(nodes.ModelRuntime{Resolve: usecase.BindModel(owner, store), Client: client})
	previous := len(daemon.Calls())
	out, _ = run.Run(t.Context(), p, pool, nil)
	if out.Status != engine.Failed {
		t.Fatal(out)
	}
	for _, call := range daemon.Calls()[previous:] {
		if strings.HasPrefix(call.Path, "dispatch/") {
			t.Fatal("used credentials from a different tenant")
		}
	}
}
