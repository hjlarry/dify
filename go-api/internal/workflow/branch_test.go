package workflow_test

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestDAGBranchAndVariables(t *testing.T) {
	graph := `{"nodes":[
 {"id":"start","data":{"type":"start"}},
 {"id":"outer","data":{"type":"if-else","cases":[
 {"case_id":"match","logical_operator":"and","conditions":[
 {"variable_selector":["start","profile","age"],"comparison_operator":"≥","value":"{{#start.min#}}"},
 {"variable_selector":["start","enabled"],"comparison_operator":"is","value":"true"}]},
 {"case_id":"other","logical_operator":"or","conditions":[
 {"variable_selector":["start","enabled"],"comparison_operator":"is","value":false},
 {"variable_selector":["unexecuted","data"],"comparison_operator":"not empty"}]}]}},
 {"id":"inner","data":{"type":"if-else","conditions":[{"variable_selector":["start","tags"],"comparison_operator":"all of","value":["go","dify"]}]}},
 {"id":"a","data":{"type":"code"}},{"id":"b","data":{"type":"code"}},{"id":"c","data":{"type":"code"}},
 {"id":"join","data":{"type":"end","outputs":[
 {"variable":"a","value_selector":["a","value"]},{"variable":"b","value_selector":["b","value"]},{"variable":"c","value_selector":["c","value"]}]}}
 ],"edges":[
 {"id":"0","source":"start","target":"outer"},
 {"id":"1","source":"outer","target":"inner","sourceHandle":"match"},
 {"id":"2","source":"outer","target":"c","sourceHandle":"other"},
 {"id":"3","source":"inner","target":"a","sourceHandle":"true"},
 {"id":"4","source":"inner","target":"b","sourceHandle":"false"},
 {"id":"5","source":"a","target":"join"},{"id":"6","source":"b","target":"join"},{"id":"7","source":"c","target":"join"}
 ]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	reg := engine.Registry{
		{Type: "start", Version: "1"}:   nodes.Start,
		{Type: "if-else", Version: "1"}: nodes.IfElse,
		{Type: "end", Version: "1"}:     nodes.End,
		{Type: "code", Version: "1"}: func(_ context.Context, in engine.Invocation, _ engine.Emit) (engine.Result, error) {
			v, err := in.Variables.Require(engine.Selector{"outer", "selected_case_id"}, engine.String)
			return engine.Result{Outputs: engine.Fields{"value": v.Text() + "/" + in.Node.ID}}, err
		},
	}
	for _, row := range []struct {
		age        int
		enabled    bool
		tags       []string
		want, path string
		skipped    []string
	}{
		{21, true, []string{"go", "dify"}, "a", "match/a", []string{"2", "7", "4", "6"}},
		{20, true, []string{"go"}, "b", "match/b", []string{"2", "7", "3", "5"}},
		{19, false, nil, "c", "other/c", []string{"1", "3", "5", "4", "6"}},
	} {
		t.Run(row.want, func(t *testing.T) {
			t.Parallel()
			pool, err := workflow.NewRunPool(t.Context(), p, workflow.Bootstrap{Inputs: engine.Fields{"min": 20, "profile": engine.Fields{"age": row.age}, "enabled": row.enabled, "tags": row.tags}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var skipped []string
			calls, joins := 0, 0
			out, err := (engine.Engine{Registry: reg}).Run(t.Context(), p, pool, func(_ context.Context, e engine.Event) error {
				switch e.Kind {
				case engine.GraphEdgeSkipped:
					skipped = append(skipped, e.Edge.ID)
				case engine.NodeRunStarted:
					if e.NodeType == "code" {
						calls++
						if e.NodeID != row.want {
							return fmt.Errorf("unselected node %q", e.NodeID)
						}
					}
					if e.NodeID == "join" {
						joins++
					}
				}
				return nil
			})
			if err != nil || joins != 1 || calls != 1 || out.Outputs[row.want] != row.path || !slices.Equal(skipped, row.skipped) {
				t.Fatal(out, err, joins, calls, skipped)
			}
			for k, v := range out.Outputs {
				if k != row.want && v != nil {
					t.Fatal("unexpected data", k, v)
				}
			}
		})
	}
}
