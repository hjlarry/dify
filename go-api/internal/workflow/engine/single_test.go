package engine_test

import (
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"slices"
	"strings"
	"testing"
)

func TestIsolatedDebugPlan(t *testing.T) {
	const graph = `{"nodes":[
 {"id":"elsewhere","data":{"type":"not-configured"}},
 {"id":"each","data":{"type":"iteration","start_node_id":"begin","iterator_selector":["s","items"],"output_selector":["job","result"]}},
 {"id":"begin","data":{"type":"iteration-start","iteration_id":"each"}},
 {"id":"job","data":{"type":"code","iteration_id":"each","retry_config":{"max_retries":2,"retry_enabled":true},"error_strategy":"default-value","default_value":[{"key":"result","type":"number","value":3}]}},
 {"id":"end","data":{"type":"end"}}],
 "edges":[{"source":"elsewhere","target":"each"},{"source":"begin","target":"job"},{"source":"each","target":"end"}]}`
	c := workflow.Compiler()
	if _, err := c.CompileNode([]byte(graph), "missing"); !errors.Is(err, engine.ErrMissingNode) {
		t.Fatal(err)
	}
	p, err := c.CompileNode([]byte(graph), "job")
	if err != nil || !slices.Equal(p.NodeIDs(), []string{"job"}) || len(p.Edges()) != 0 {
		t.Fatal(p, err)
	}
	attempts := 0
	e := iterationEngine(func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		attempts++
		return engine.Result{}, errors.New("fail")
	}, 1)
	var fallback bool
	out, err := e.Run(t.Context(), p, nil, func(ctx context.Context, ev engine.Event) error {
		if ev.Kind == engine.NodeRunException {
			fallback = ev.Result.Outputs["result"] != nil
		}
		return nil
	})
	if err != nil || attempts != 1 || !fallback {
		t.Fatal(out, err, attempts, fallback)
	}
	p, err = c.CompileNode([]byte(graph), "each")
	if err != nil || !slices.Equal(p.NodeIDs(), []string{"each"}) {
		t.Fatal(p, err)
	}
	vars := engine.NewPool()
	put(t, vars, engine.Selector{"s", "items"}, []any{1, 2})
	attempts = 0
	out, err = e.Run(t.Context(), p, vars, nil)
	if err != nil || attempts != 6 {
		t.Fatal(out, err, attempts)
	}
	invalid := strings.ReplaceAll(graph, `"source":"begin"`, `"source":"elsewhere"`)
	if _, err = c.CompileNode([]byte(invalid), "each"); err == nil {
		t.Fatal("accepted invalid container edge")
	}
}
