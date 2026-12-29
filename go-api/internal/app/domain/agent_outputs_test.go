package domain

import (
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestComposerNodeJobShapes(t *testing.T) {
	for _, raw := range []string{
		`{"output_routes":{"enabled":true}}`,
		`{"output_routes":{"enabled":true,"routes":[{"id":"branch"},{"id":"branch"}]}}`,
		`{"output_routes":{"routes":[{"id":"fail-branch"}]}}`,
		`{"declared_outputs":[{"name":"text","type":"string"}]}`,
		`{"declared_outputs":[{"name":"bad-id","type":"file"}]}`,
		`{"declared_outputs":[{"name":"nested","type":"object","children":[{"type":"array","name":"a","array_item":{"type":"array"}}]}]}`,
		`{"declared_outputs":[{"name":"items","type":"array","array_item":{"type":"number","children":[{"name":"id","type":"string"}]}}]}`,
		`{"declared_outputs":[{"name":"items","type":"array","array_item":{"type":"file"},"failure_strategy":{"on_failure":"default_value","default_value":[{"transfer_method":"local_file","reference":"raw-id"}]}}]}`,
		`{"declared_outputs":[{"name":"amount","type":"number","failure_strategy":{"on_failure":"default_value","default_value":true}}]}`,
		`{"declared_outputs":[{"name":"amount","type":"string","failure_strategy":{"on_failure":"default_value"}}]}`,
		`{"declared_outputs":[{"name":"asset","type":"file","check":{"enabled":true}}]}`,
	} {
		if _, err := StoredNodeJob(raw); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	raw := `{"declared_outputs":[
 {"name":"table","type":"array","failure_strategy":null},
 {"name":"report","type":"object","children":[{"name":"attachment","type":"file"}]},
 {"name":"items","type":"array","array_item":{"type":"file"},"failure_strategy":{"on_failure":"default_value","default_value":[{"transfer_method":"local_file","reference":"` + engine.FileReference("record") + `"}]}}]}`
	job, err := StoredNodeJob(raw)
	if err != nil {
		t.Fatal(err)
	}
	outputs := entries(job["declared_outputs"])
	first := obj(outputs[0])
	child := obj(entries(obj(outputs[1])["children"])[0])
	if obj(first["array_item"])["type"] != "object" || obj(first["failure_strategy"])["on_failure"] != "stop" || child["required"] != true || obj(child["file"])["mime_types"] == nil {
		t.Fatal(job)
	}
	c, err := ParseAgentComposer(map[string]any{"variant": "workflow", "save_strategy": "node_job_only", "node_job": job}, true)
	if err != nil || len(EffectiveAgentOutputs(obj(c.Input["node_job"]))) != 4 {
		t.Fatal(c, err)
	}
}
