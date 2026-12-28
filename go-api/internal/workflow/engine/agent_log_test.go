package engine_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestAgentLogStream(t *testing.T) {
	p := plan(t, `{"nodes":[{"id":"s","data":{"type":"start"}},{"id":"a","data":{"type":"agent"}},{"id":"say","data":{"type":"answer","answer":"{{#a.text#}}"}}],"edges":[{"source":"s","target":"a"},{"source":"a","target":"say"}]}`)
	log := engine.Fields{"id": "message", "status": "start", "data": engine.Fields{"name": "tool"}}
	run := engine.Engine{Registry: engine.Registry{key("start"): nodes.Start, key("answer"): nodes.Answer}}
	run.Registry[key("agent")] = func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		if !errors.Is(emit(engine.Chunk{Selector: engine.Selector{"a", "text"}, AgentLog: log, Text: "private"}), engine.ErrSelector) {
			return engine.Result{}, errors.New("accepted mixed event")
		}
		if err := emit(engine.Chunk{Selector: engine.Selector{"a", "agent_log"}, AgentLog: log}); err != nil {
			return engine.Result{}, err
		}
		if log["data"].(engine.Fields)["name"] != "tool" {
			return engine.Result{}, errors.New("sink mutated original")
		}
		log["status"] = "done"
		if err := emit(engine.Chunk{Selector: engine.Selector{"a", "text"}, Text: "ok", Final: true}); err != nil {
			return engine.Result{}, err
		}
		return engine.Result{Outputs: engine.Fields{"text": "ok"}}, nil
	}
	var visible strings.Builder
	run.Visible = func(_ context.Context, e engine.Event) error {
		if e.AgentLog != nil || e.Kind == engine.NodeRunAgentLog {
			return errors.New("exposed private log")
		}
		visible.WriteString(e.Chunk.Text)
		return nil
	}
	var previous engine.Event
	_, err := run.Run(t.Context(), p, nil, func(ctx context.Context, e engine.Event) error {
		if e.Kind == engine.NodeRunAgentLog {
			previous = e
			e.AgentLog["data"].(engine.Fields)["name"] = "change"
		}
		if e.Kind == engine.NodeRunStreamChunk && e.NodeID == "a" && (previous.InvocationID != e.InvocationID || previous.Sequence+1 != e.Sequence) {
			return errors.New("unordered log")
		}
		return nil
	})
	if err != nil || previous.AgentLog["status"] != "start" || visible.String() != "ok" {
		t.Fatal(previous, err, visible.String())
	}
	failed := errors.New("consumer unavailable")
	_, err = run.Run(t.Context(), p, nil, func(ctx context.Context, e engine.Event) error {
		if e.Kind == engine.NodeRunAgentLog {
			return failed
		}
		return nil
	})
	if !errors.Is(err, failed) {
		t.Fatal(err)
	}
}
