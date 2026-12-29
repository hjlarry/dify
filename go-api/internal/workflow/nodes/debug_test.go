package nodes_test

import (
	"context"
	"errors"
	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"testing"
)

func TestDebugInputs(t *testing.T) {
	const graph = `{"nodes":[{"id":"n","data":{"type":"code","variables":[
    {"variable":"name","value_selector":["s","user","profile","name"]},
    {"variable":"object","value_selector":["s","user"]},
    {"variable":"secret","value_selector":["env","key"]},
    {"variable":"attachment","value_selector":["s","files"]}]}}]}`
	p, err := workflow.Compiler().CompileNode([]byte(graph), "n")
	if err != nil {
		t.Fatal(err)
	}
	bindings := nodes.DebugInputs(p)
	vars := engine.NewPool()
	key := engine.Selector{"env", "key"}
	v, _ := engine.Typed(engine.Secret, "value")
	if err := vars.Set(key, v); err != nil {
		t.Fatal(err)
	}
	inputs := engine.Fields{"secret": "override", "n.name": "Li", "name": "ignored", "object": engine.Fields{"profile": engine.Fields{"age": 2}}, "#s.files#": []any{}, "other": "unused"}
	if err := nodes.ApplyDebugInputs(t.Context(), vars, bindings, inputs, nil); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"name": "Li", "age": "2"} {
		value, ok := vars.Get(engine.Selector{"s", "user", "profile", name})
		if !ok || value.Text() != want {
			t.Fatal(name, value)
		}
	}
	if val, _ := vars.Get(key); !val.Sensitive() || val.Text() != "value" {
		t.Fatal("env changed")
	}
	if err := nodes.ApplyDebugInputs(t.Context(), vars, bindings, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := nodes.ApplyDebugInputs(t.Context(), engine.NewPool(), bindings, nil, nil); err == nil {
		t.Fatal("missing required input accepted")
	}
	var denied = errors.New("not granted")
	inputs["attachment"] = []any{engine.Fields{"type": "image", "transfer_method": "local_file"}}
	err = nodes.ApplyDebugInputs(t.Context(), vars, bindings, inputs, func(_ context.Context, _ engine.Fields, author bool) (engine.File, error) {
		if author {
			t.Fatal("untrusted file became author default")
		}
		return engine.File{}, denied
	})
	if !errors.Is(err, denied) {
		t.Fatal(err)
	}
}

func TestContainerDebugInputs(t *testing.T) {
	p, err := workflow.Compiler().CompileNode([]byte(`{"nodes":[
    {"id":"each","data":{"type":"iteration","start_node_id":"begin","iterator_selector":["s","items"],"output_selector":["job","result"]}},
    {"id":"begin","data":{"type":"iteration-start","iteration_id":"each"}},
    {"id":"job","data":{"type":"code","iteration_id":"each","variables":[{"variable":"item","value_selector":["each","item"]},{"variable":"q","value_selector":["s","query"]}]}}
    ],"edges":[{"source":"begin","target":"job"}]}`), "each")
	if err != nil {
		t.Fatal(err)
	}
	bindings := nodes.DebugInputs(p)
	vars := engine.NewPool()
	err = nodes.ApplyDebugInputs(t.Context(), vars, bindings, engine.Fields{"job.q": "hi", "input_selector": []any{"a"}, "#each.item#": "ignored"}, nil)
	if err != nil || len(bindings) != 2 || vars.ByPrefix("s")["query"] != "hi" || len(vars.ByPrefix("each")) != 0 {
		t.Fatal(bindings, err)
	}
}

func TestStrictDebugInputs(t *testing.T) {
	inputs := engine.Fields{"source": "value", "a.#s.query#": "selected", "s.query": "legacy", "#n.key#": nil}
	bindings := []nodes.DebugInput{
		{Path: engine.Selector{"up", "value"}, Key: "a.source", Local: "source"},
		{Path: engine.Selector{"s", "query"}, Key: "a.#s.query#", Local: "#s.query#", AllowNull: true},
		{Path: engine.Selector{"env", "token"}, Key: "a.secret", Local: "secret"},
		{Path: engine.Selector{"n", "key"}, Key: "a.#n.key#", Local: "#n.key#"},
	}
	got, err := nodes.StrictDebugInputs(bindings, inputs)
	if err != nil || len(got) != 3 || got["a.#s.query#"] != "selected" || len(inputs) != 4 {
		t.Fatal(got, err)
	}
	got, err = nodes.StrictDebugInputs(bindings, engine.Fields{"metadata_filter.s.query": "old"})
	if err != nil || got["a.#s.query#"] != "old" {
		t.Fatal(got, err)
	}
	_, err = nodes.StrictDebugInputs(bindings, engine.Fields{"secret": "not-allowed", "x": nil})
	if err == nil || err.Error() != "The node does not read inputs ['secret', 'x']. It reads: ['#n.key#', '#s.query#', 'source']" {
		t.Fatal(err)
	}
}
