package nodes_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

const outputJob = `{"declared_outputs":[{"name":"doc","type":"file"},{"name":"images","type":"array","array_item":{"type":"file"}},{"name":"rows","type":"array","array_item":{"type":"object","children":[{"name":"id","type":"number"},{"name":"ok","type":"boolean","required":false}]}},{"name":"comment","type":"string","required":false,"description":"why"}],"output_routes":{"enabled":true,"routes":[{"id":"yes","name":"Above {{#s.score#}}","label":"Above"},{"id":"no","name":"Below"}]}}`

func schemaFixture(t *testing.T, input string) (nodes.NativeJob, *engine.Pool) {
	t.Helper()
	var job nodes.NativeJob
	if err := json.Unmarshal([]byte(input), &job); err != nil {
		t.Fatal(err)
	}
	p := engine.NewPool("s")
	if err := p.Set(engine.Selector{"s", "score"}, 10); err != nil {
		t.Fatal(err)
	}
	return job, p
}

func TestNativeOutputSchema(t *testing.T) {
	job, p := schemaFixture(t, outputJob)
	cfg, err := job.OutputLayer(p)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(cfg)
	for _, part := range []string{`"required":["switch","doc","images","rows"]`, `"required":["id"]`, "Above 10", "final_output.doc", "final_output.images", "AgentStubFileMapping"} {
		if !strings.Contains(string(data), part) {
			t.Error("missing", part)
		}
	}
	for _, raw := range []string{
		`{"declared_outputs":[{"name":"switch","type":"string"}]}`,
		`{"declared_outputs":[{"name":"x","type":"array","array_item":{"type":"array"}}]}`,
		`{"declared_outputs":[{"name":"x","type":"number","failure_strategy":{"retry":{"max_retries":11}}}]}`,
		`{"output_routes":{"enabled":true,"routes":[{"id":"x","name":"signed"},{"id":"y"}]}}`,
		`{"output_routes":{"enabled":true,"routes":[{"id":"x","name":"signed"},{"id":"x","name":"unsigned"}]}}`,
	} {
		job, p := schemaFixture(t, raw)
		if _, err := job.OutputLayer(p); err == nil {
			t.Error(raw)
		}
	}
}
