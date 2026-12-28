package repo_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/platform/pgtest"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/repo"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestWorkflowStreamProjection(t *testing.T) {
	s := repo.Runs{Pool: pgtest.Open(t)}
	e := execution(t, s)
	e.Definition.Graph = `{"nodes":[{"id":"s","data":{"type":"start","title":"Inputs"}},
{"id":"t","data":{"type":"tool","title":"Lookup","retry_config":{"retry_enabled":true,"max_retries":1}}},
{"id":"a","data":{"type":"answer","title":"Reply","answer":"Response {{#t.text#}}!"}}],
"edges":[{"source":"s","target":"t"},{"source":"t","target":"a"}]}`
	pgtest.Exec(t, s.Pool, "UPDATE workflows SET graph=$2 WHERE id=$1", e.Owner.Workflow, e.Definition.Graph)
	ctx := t.Context()
	j := dispatch(t, s, e)
	pos, err := s.Position(ctx, j)
	if err != nil || !bytes.Contains(pos.Creator, []byte("client-id")) || pos.Index != 0 {
		t.Fatal(pos, err)
	}
	h := usecase.NewHistory(s, j, pos)
	p, err := workflow.Compiler().Compile([]byte(e.Definition.Graph), "")
	if err != nil {
		t.Fatal(err)
	}
	pool := engine.NewPool(p.Namespaces()...)
	secret, _ := engine.Typed(engine.Secret, "private-egress-key")
	if _, err = pool.Apply(engine.Write{Selector: engine.Selector{"env", "secret"}, Value: secret}); err != nil {
		t.Fatal(err)
	}
	if err = pool.Set(engine.Selector{"s", "n"}, 42); err != nil {
		t.Fatal(err)
	}
	runtime := nodes.Runtime{Owner: j.Owner}
	dispatcher := runtime.Engine()
	dispatcher.Visible = h.Visible
	dispatcher.Registry[engine.Key{Type: "tool", Version: "1"}] = func(ctx context.Context, in engine.Invocation, emit engine.Emit) (engine.Result, error) {
		if in.Attempt == 1 {
			return engine.Result{Usage: engine.Usage{Total: 2}}, errors.New("unavailable")
		}
		if err := emit(engine.Chunk{Selector: engine.Selector{"t", "other"}, Text: "never-visible", Final: true}); err != nil {
			return engine.Result{}, err
		}
		if err := emit(engine.Chunk{Selector: engine.Selector{"t", "text"}, Text: "世界", Final: true}); err != nil {
			return engine.Result{}, err
		}
		return engine.Result{Usage: engine.Usage{Total: 5}, Inputs: engine.Fields{"credential": secret}, Outputs: engine.Fields{"text": "世界"}}, nil
	}
	out, err := dispatcher.Run(ctx, p, pool, h.Observe)
	if err != nil || out.Usage.Total != 7 || out.Steps != 4 || out.Status != engine.PartialSucceeded || out.Exceptions != 1 {
		t.Fatal(out, err)
	}
	end, err := h.Completion(out, false)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Finish(ctx, j, end); err != nil {
		t.Fatal(err)
	}
	events, err := s.Events(ctx, e.Owner.Principal(), e.Owner.Run, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	var visible strings.Builder
	var kinds []string
	for _, ev := range events {
		if bytes.Contains(ev.Body, []byte("private-egress-key")) || bytes.Contains(ev.Body, []byte("never-visible")) {
			t.Fatal("leaked private data", ev.Kind)
		}
		var v struct {
			Event string
			Task  string `json:"task_id"`
			Data  engine.Fields
		}
		if json.Unmarshal(ev.Body, &v) != nil || v.Task != e.Task || v.Event != ev.Kind {
			t.Fatal(string(ev.Body))
		}
		if ev.Kind == "text_chunk" {
			visible.WriteString(v.Data["text"].(string))
			continue
		}
		if ev.Kind == "node_finished" && v.Data["title"] == "Inputs" {
			o := v.Data["outputs"].(map[string]any)
			if o["n"] != 42.0 || len(o) != 1 {
				t.Fatal(o)
			}
		}
		kinds = append(kinds, ev.Kind)
	}
	if visible.String() != "Response 世界!" || !slices.Equal(kinds, []string{"workflow_started", "node_started", "node_finished", "node_started", "node_retry", "node_finished", "node_started", "node_finished", "workflow_finished"}) {
		t.Fatal(kinds, visible.String())
	}
	var nodes, leaks, retries int
	if err = s.Pool.QueryRow(ctx, `SELECT count(*),count(*) FILTER(WHERE concat(inputs,process_data,outputs) LIKE '%private-egress-key%'),count(*) FILTER(WHERE status='retry') FROM workflow_node_executions WHERE workflow_run_id=$1`, j.Owner.Run).Scan(&nodes, &leaks, &retries); err != nil || leaks != 0 || nodes != 4 || retries != 1 {
		t.Fatal(nodes, leaks, retries, err)
	}
}
