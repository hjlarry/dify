package nodes_test

import (
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func TestFormObjectAndEndSelectors(t *testing.T) {
	graph := `{"nodes":[{"id":"in","data":{"type":"start","variables":[{"type":"json_object","variable":"payload","required":true,"json_schema":{"type":"object","properties":{"title":{"$ref":"#/definitions/title"}},"definitions":{"title":{"type":"string","minLength":3}},"required":["title"]}}]}},{"id":"out","data":{"type":"end","outputs":[{"variable":"value","value_selector":["in","payload"]},{"variable":"missing","value_selector":["in","not-found"]},{"variable":"value","value_selector":["in","payload","title"]}]}}],"edges":[{"source":"in","target":"out"}]}`
	p, err := workflow.Compiler().Compile([]byte(graph), "")
	if err != nil {
		t.Fatal(err)
	}
	reg := engine.Registry{{Type: "start", Version: "1"}: nodes.Start, {Type: "end", Version: "1"}: nodes.End}
	run := engine.Engine{Registry: reg}
	for _, test := range []struct {
		value any
		msg   string
	}{
		{nil, "is required"}, {"wrong", "must be an object"}, {engine.Fields{"title": "a"}, "does not match schema"}, {engine.Fields{"title": "Title"}, ""},
	} {
		pool := engine.NewPool()
		if err := pool.Set(engine.Selector{"in", "payload"}, test.value); err != nil {
			t.Fatal(err)
		}
		out, err := run.Run(t.Context(), p, pool, nil)
		if test.msg != "" {
			if err == nil || !strings.Contains(err.Error(), test.msg) || out.Steps != 1 {
				t.Fatalf("want %s, got %v %v", test.msg, out, err)
			}
		} else if err != nil || out.Steps != 2 || len(out.Outputs) != 2 || out.Outputs["missing"] != nil || out.Outputs["value"] != "Title" {
			t.Fatal(out, err)
		}
	}
	blocked, err := workflow.Compiler().Compile([]byte(strings.Replace(graph, "#/definitions/title", "file:///schema.json", 1)), "")
	if err != nil {
		t.Fatal(err)
	}
	pool := engine.NewPool()
	if err = pool.Set(engine.Selector{"in", "payload"}, engine.Fields{"title": "ok!"}); err != nil {
		t.Fatal(err)
	}
	if _, err = run.Run(t.Context(), blocked, pool, nil); err == nil || !strings.Contains(err.Error(), "invalid JSON schema") {
		t.Fatal("schema loaded an external resource", err)
	}
}
