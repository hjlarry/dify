package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/fragment"
)

type canvasScript struct {
	turns    [][]provider.Chunk
	requests []provider.LLMRequest
	before   func(int, int)
	events   []provider.Object
	stopAt   string
}

func (c *canvasScript) Schema(context.Context, provider.Model) (provider.Object, error) {
	return provider.Object{"parameter_rules": []provider.Object{{"name": "reasoning_effort", "options": []string{"low", "high"}}}}, nil
}

func (c *canvasScript) InvokeLLM(_ context.Context, r provider.LLMRequest, emit func(provider.Chunk) error) error {
	i := len(c.requests)
	if i >= len(c.turns) {
		return errors.New("unexpected model round")
	}
	c.requests = append(c.requests, r)
	for j, delta := range c.turns[i] {
		if c.before != nil {
			c.before(i, j)
		}
		if err := emit(delta); err != nil {
			return err
		}
	}
	return nil
}

func canvasChunk(finish string, calls ...[3]string) provider.Chunk {
	var c provider.Chunk
	var entries []any
	for _, call := range calls {
		entries = append(entries, provider.Object{"id": call[0], "type": "function", "function": provider.Object{"name": call[1], "arguments": call[2]}})
	}
	c.Delta.Message = provider.Object{"content": "", "tool_calls": entries}
	c.Delta.FinishReason = finish
	return c
}

func canvasTurn(name, args string) []provider.Chunk {
	return []provider.Chunk{canvasChunk("tool_calls", [3]string{"id", name, args})}
}

func (s *canvasScript) run(t *testing.T, req fragment.Request, lookup FragmentLookup) error {
	t.Helper()
	g := Generator{Client: s}
	model := fragment.Model{Provider: "p", Name: "n"}
	session, err := fragment.NewSession(req, fragment.EditorOptions{Model: model}, fragment.Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	err = g.EditCanvas(t.Context(), req, session, model, lookup, func(e provider.Object) error {
		s.events = append(s.events, e)
		if e["event"] == s.stopAt {
			return context.Canceled
		}
		return nil
	})
	if v, _ := session.Lookup("list_files", nil); len(v.([]string)) != 0 {
		t.Fatal("session not released")
	}
	return err
}

func (s *canvasScript) eventsOf(kind string) []provider.Object {
	var result []provider.Object
	for _, v := range s.events {
		if v["event"] == kind {
			result = append(result, v)
		}
	}
	return result
}

func TestFragmentStreamBeforeFinish(t *testing.T) {
	first := canvasChunk("", [3]string{"c", "emit_operation", `{"kind":"llm","id":`})
	tail := canvasChunk("", [3]string{"c", "", `"m","prompt":"hello"}`})
	done := canvasChunk("tool_calls", [3]string{"f", "final_result", "{}"})
	done.Delta.Usage = provider.Object{"completion_tokens": 12}
	s := canvasScript{turns: [][]provider.Chunk{{first, tail, done}}}
	s.before = func(_, i int) {
		if (i == 2) != (len(s.eventsOf("plan")) == 1) {
			t.Fatalf("premature or missing preview before chunk %d", i)
		}
	}
	if err := s.run(t, fragment.Request{Effort: "high"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(s.requests) != 1 || s.requests[0].Parameters["reasoning_effort"] != "high" || !s.requests[0].Stream {
		t.Fatal("invocation parameters")
	}
	if !slices.Equal(s.eventsOf("outline")[0]["steps"].([]string), []string{"llm"}) || len(s.eventsOf("result")) != 1 {
		t.Fatal(s.events)
	}
	progress := s.eventsOf("generation_progress")
	if len(progress) < 2 || progress[0]["tokens_per_second"] != nil || progress[len(progress)-1]["tokens_per_second"] == nil {
		t.Fatal(progress)
	}
}

// spec: workflow-point-and-talk/check-references-at-completion
// spec: workflow-point-and-talk/keep-platform-managed-secrets-outside-model-context
func TestFragmentPrivateRepair(t *testing.T) {
	secret := "private-canary"
	d := fragment.Draft{Nodes: []fragment.Node{{ID: "s", Data: provider.Object{"type": "start", "api_key": secret}}}}
	req := fragment.Request{Draft: &d, Instruction: "edit", Effort: "unavailable"}
	s := canvasScript{turns: [][]provider.Chunk{
		canvasTurn("inspect_node", `{"node_id":"s","include_config":true}`),
		canvasTurn("emit_operation", `{"id":"m","kind":"llm","prompt":"hello"}`),
		canvasTurn("final_result", "{}"),
		canvasTurn("apply_edits", `{"operations":[{"kind":"link","id":"s","target":"m"},{"kind":"end","id":"e","inputs":[{"name":"result","source":"m"}]},{"kind":"link","id":"m","target":"e"}]}`),
		canvasTurn("final_result", "{}"),
	}}
	if err := s.run(t, req, nil); err != nil {
		t.Fatal(err)
	}
	if len(s.requests) != 5 || len(s.eventsOf("plan")) != 2 || len(s.eventsOf("result")) != 1 {
		t.Fatal(s.events)
	}
	for _, r := range s.requests {
		raw, _ := json.Marshal(r.Messages)
		if strings.Contains(string(raw), secret) || r.Parameters["reasoning_effort"] != "low" {
			t.Fatal("unsafe prompt or invalid model effort")
		}
	}
	msgs := s.requests[3].Messages
	if !strings.Contains(fmt.Sprint(msgs[len(msgs)-1]["content"]), "unreachable") {
		t.Fatal("missing repair diagnostic")
	}
	for _, e := range s.events {
		if plan, ok := e["plan"].(fragment.Plan); ok && (plan.Changes == nil || len(plan.Operations) > 0) {
			t.Fatal("private draft operations exposed")
		}
		if raw, _ := json.Marshal(e); strings.Contains(string(raw), secret) {
			t.Fatal("private data in activity")
		}
	}
}

// spec: workflow-point-and-talk/finish-after-discovery-is-exhausted
func TestFragmentDiscoveryAndRecoveryLimits(t *testing.T) {
	lookup := canvasTurn("list_models", "{}")
	clarify := canvasTurn("final_result", `{"clarification":"Which model?"}`)
	s := canvasScript{turns: [][]provider.Chunk{lookup, lookup, lookup, lookup, clarify}}
	calls := 0
	if err := s.run(t, fragment.Request{}, func(_ context.Context, name string, args provider.Object) any {
		calls++
		if name != "list_models" || args["query"] != "" {
			t.Fatal(name, args)
		}
		return provider.Object{"models": []any{}}
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 3 || len(s.eventsOf("tool_started")) != 3 || len(s.eventsOf("tool_finished")) != 3 || len(s.requests[3].Tools) != 6 {
		t.Fatal(calls)
	}
	if s.requests[3].Messages[len(s.requests[3].Messages)-1]["content"] != fragment.LookupGuidance() {
		t.Fatal("no lookup guidance")
	}
	var batch [][3]string
	for i := range 35 {
		batch = append(batch, [3]string{fmt.Sprint(i), "list_files", "{}"})
	}
	s = canvasScript{turns: [][]provider.Chunk{{canvasChunk("tool_calls", batch...)}, clarify}}
	if err := s.run(t, fragment.Request{}, nil); err != nil || len(s.eventsOf("tool_finished")) != 32 || len(s.requests[1].Tools) != 6 {
		t.Fatal(err)
	}
	invalid := canvasTurn("emit_operation", `{"kind":"unrecognized","id":"x","private":"sensitive-text"}`)
	s = canvasScript{turns: [][]provider.Chunk{invalid, invalid, invalid}}
	var failure *FragmentError
	if err := s.run(t, fragment.Request{}, nil); !errors.As(err, &failure) || !failure.Repairable || !strings.Contains(failure.Message, "Invalid canvas operation") || strings.Contains(failure.Message, "sensitive-text") {
		t.Fatal(err)
	}
	s = canvasScript{turns: [][]provider.Chunk{invalid, clarify}}
	if err := s.run(t, fragment.Request{}, nil); err != nil || len(s.eventsOf("result")) != 1 {
		t.Fatal(err)
	}
}

func TestFragmentInterruptedTurn(t *testing.T) {
	edit := [3]string{"x", "emit_operation", `{"kind":"llm","id":"a"}`}
	altered := [3]string{"x", "emit_operation", `{"kind":"llm","id":"b"}`}
	for _, tc := range []struct {
		chunks []provider.Chunk
		want   string
	}{
		{[]provider.Chunk{canvasChunk("", edit), canvasChunk("tool_calls", altered)}, "changed after"},
		{[]provider.Chunk{canvasChunk("", edit)}, "ended before"},
		{[]provider.Chunk{canvasChunk("length", edit)}, "ended before"},
		{[]provider.Chunk{canvasChunk("content_filter", edit)}, "ended before"},
	} {
		s := canvasScript{turns: [][]provider.Chunk{tc.chunks}}
		var failure *FragmentError
		if err := s.run(t, fragment.Request{}, nil); !errors.As(err, &failure) || failure.Repairable || !strings.Contains(failure.Message, tc.want) || len(s.eventsOf("result")) != 0 {
			t.Fatal(err)
		}
	}
	none := []provider.Chunk{canvasChunk("stop")}
	s := canvasScript{turns: [][]provider.Chunk{none, none, none}}
	if err := s.run(t, fragment.Request{}, nil); err == nil || !strings.Contains(err.Error(), "did not call final_result") {
		t.Fatal(err)
	}
	s = canvasScript{turns: [][]provider.Chunk{{canvasChunk("", edit), canvasChunk("stop")}}, stopAt: "plan"}
	if err := s.run(t, fragment.Request{}, nil); !errors.Is(err, context.Canceled) || len(s.requests) != 1 {
		t.Fatal(err)
	}
}

func TestFragmentMaximumOperations(t *testing.T) {
	calls := [][3]string{}
	for i := range fragment.MaxOperations + 1 {
		calls = append(calls, [3]string{fmt.Sprint(i), "emit_operation", fmt.Sprintf(`{"kind":"llm","id":"n%d"}`, i)})
	}
	s := canvasScript{turns: [][]provider.Chunk{{canvasChunk("tool_calls", calls...)}}}
	if err := s.run(t, fragment.Request{}, nil); err == nil || !strings.Contains(err.Error(), "64 operation limit") || len(s.eventsOf("plan")) != fragment.MaxOperations {
		t.Fatal(err)
	}
	steps := s.eventsOf("outline")
	if len(steps[len(steps)-1]["steps"].([]string)) != 6 {
		t.Fatal("outline unbounded")
	}
}
