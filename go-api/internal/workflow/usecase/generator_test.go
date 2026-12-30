package usecase

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

type plannerClient struct {
	calls     []provider.LLMRequest
	responses []any
	schemas   int
}

func (c *plannerClient) Schema(context.Context, provider.Model) (provider.Object, error) {
	c.schemas++
	return provider.Object{"parameter_rules": []provider.Object{{"name": "max_tokens", "max": float64(8192)}}}, nil
}

func (c *plannerClient) InvokeLLM(ctx context.Context, in provider.LLMRequest, emit func(provider.Chunk) error) error {
	c.calls = append(c.calls, in)
	if len(c.responses) == 0 {
		return errors.New("unexpected invocation")
	}
	v := c.responses[0]
	c.responses = c.responses[1:]
	if err, ok := v.(error); ok {
		return err
	}
	var chunk provider.Chunk
	chunk.Delta.Message = provider.Object{"content": v}
	if err := emit(chunk); err != nil {
		return err
	}
	if v == "partial" {
		return provider.ErrDaemon
	}
	return nil
}

const simplePlan = `{"nodes":[{"id":"s","node_type":"start"},{"id":"e","node_type":"end"}],"edges":[{"source":"s","target":"e"}]}`

func TestPlanWorkflow(t *testing.T) {
	c := &plannerClient{responses: []any{"<think>private", `{"nodes":[1]}`, simplePlan}}
	r := generation.Request{Mode: "auto", Instruction: " refactor ", Current: &generation.Graph{Nodes: []generation.Object{{"id": "s", "data": generation.Object{"title": "go", "type": "start", "secret": "private"}}}, Edges: []generation.Object{{"source": "s", "target": "e", "sourceHandle": "case"}}}}
	params := provider.Object{"temperature": 0.7}
	g := Generator{Client: c, Parameters: params}
	plan, failure := g.Plan(t.Context(), r, "tools")
	if failure != nil || plan.Mode != "workflow" || len(c.calls) != 3 || c.schemas != 1 || params["max_tokens"] != nil || params["temperature"] != 0.7 {
		t.Fatal(plan, failure)
	}
	for i, req := range c.calls {
		if req.Stream || req.Parameters["temperature"] != 0.2 || req.Parameters["max_tokens"] != 8192 || req.Messages[0]["content"] != generation.PlannerSystem {
			t.Fatal(i)
		}
		prompt := req.Messages[1]["content"].(string)
		if !strings.Contains(prompt, "source_handle='case'") || !strings.Contains(prompt, "auto (choose workflow or advanced-chat)") || strings.Contains(prompt, "private") {
			t.Fatal(prompt)
		}
	}
	correction := c.calls[1].Messages[2]["content"].(string)
	if !strings.Contains(correction, "INVALID_JSON") || strings.Contains(correction, "private") || c.calls[2].Messages[2]["content"] != generation.TopologyHint {
		t.Fatal(correction)
	}
}

func TestPlanBudgets(t *testing.T) {
	for _, tc := range []struct {
		replies []any
		code    string
	}{
		{[]any{`{"nodes":[]}`}, "EMPTY_PLAN"},
		{[]any{"bad", "bad"}, "INVALID_JSON"},
		{[]any{"{}", "{}"}, "INVALID_SCHEMA"},
		{[]any{&provider.PluginError{Status: 401}}, "MODEL_ERROR"},
		{[]any{provider.ErrSettlement}, "MODEL_ERROR"},
		{[]any{"partial"}, "MODEL_ERROR"},
	} {
		c := &plannerClient{responses: tc.replies}
		g := Generator{Client: c, Parameters: provider.Object{"max_tokens": 30000}}
		_, issue := g.Plan(t.Context(), generation.Request{Mode: "workflow"}, "")
		if issue == nil || issue.Code != tc.code || len(c.calls) != len(tc.replies) || c.schemas != 0 || c.calls[0].Parameters["max_tokens"] != 30000 {
			t.Fatal(issue, len(c.calls), c.schemas)
		}
	}
}

func TestGenerationTransientRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		c := &plannerClient{responses: []any{&provider.PluginError{Status: 503}, &provider.PluginError{Kind: "InvokeRateLimitError"}, simplePlan}}
		g := Generator{Client: c}
		start := time.Now()
		if _, issue := g.Plan(ctx, generation.Request{Mode: "workflow"}, ""); issue != nil || len(c.calls) != 3 || time.Since(start) != 2*time.Second {
			t.Fatal(issue)
		}
		c.responses = []any{provider.ErrDaemon, simplePlan}
		time.AfterFunc(50*time.Millisecond, cancel)
		_, err := g.invoke(ctx, nil, nil)
		if !errors.Is(err, context.Canceled) || len(c.calls) != 4 {
			t.Fatal(err)
		}
	})
}

func TestGeneratorToolRouter(t *testing.T) {
	c := &plannerClient{responses: []any{`{"needs_tools":false,"queries":[]}`, "bad"}}
	g := Generator{Client: c, Parameters: provider.Object{"temperature": 0.8, "max_tokens": 5000}}
	r := generation.Request{Instruction: "hello", IdealOutput: "ok"}
	tools := make([]generation.Tool, 26)
	for i := range tools {
		tools[i] = generation.Tool{Kind: "builtin", Provider: "demo", Name: "task" + strconv.Itoa(i)}
	}
	if got := g.PromptCatalogue(t.Context(), r, tools[:24]); len(c.calls) != 0 || !strings.Contains(got, "task23") {
		t.Fatal(got)
	}
	if got := g.PromptCatalogue(t.Context(), r, tools); got != "" || len(c.calls) != 1 || c.calls[0].Parameters["max_tokens"] != 256 || g.Parameters["max_tokens"] != 5000 {
		t.Fatal(got)
	}
	if got := g.PromptCatalogue(t.Context(), r, tools); !strings.Contains(got, "task25") || len(c.calls) != 2 {
		t.Fatal(got)
	}
}

func TestGeneratePlanDelivery(t *testing.T) {
	c := &plannerClient{responses: []any{simplePlan}}
	g := Generator{Client: c}
	disconnected := errors.New("stream closed")
	calls := 0
	_, err := g.Generate(t.Context(), generation.Request{Mode: "auto"}, "p", "chat", nil, func(plan provider.Object) error {
		calls++
		if plan["event"] != "plan" || plan["mode"] != "workflow" {
			t.Fatal(plan)
		}
		return disconnected
	})
	if !errors.Is(err, disconnected) || calls != 1 || len(c.calls) != 1 {
		t.Fatal(err, calls, len(c.calls))
	}
}
