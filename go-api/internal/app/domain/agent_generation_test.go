package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestAgentGeneration(t *testing.T) {
	const src = `{"type":"agent","agent_node_kind":"dify_agent","version":"2","agent_output_routes":{"enabled":true,"routes":[{"id":"a"},{"id":"b"}]},"agent_declared_outputs":[{"name":"x","type":"object","children":[{"name":"label","type":"string"}]},{"name":"arr","type":"array"}]}`
	var config map[string]any
	if err := json.Unmarshal([]byte(src), &config); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(config)
	if issues := AgentGenerationErrors(config); len(issues) != 0 {
		t.Fatal(issues)
	}
	for key, want := range map[string]bool{"x": true, "x.label": true, "x.label.z": false, "x.y": false, "arr": true, "arr.0": false, "text": true, "switch": true, "_session": false} {
		if DeclaresAgentOutput(config, strings.Split(key, ".")) != want {
			t.Error(key)
		}
	}
	if after, _ := json.Marshal(config); string(before) != string(after) {
		t.Fatal("output inspection wrote back defaults")
	}
	config["agent_output_routes"] = map[string]any{"enabled": false}
	if DeclaresAgentOutput(config, []string{"switch"}) {
		t.Fatal("inactive output")
	}
	config["agent_output_routes"] = map[string]any{"enabled": true, "routes": []any{map[string]any{"id": "source"}}}
	issues := AgentGenerationErrors(config)
	if len(issues) != 2 || !reflect.DeepEqual(issues[1].Location, []any{"output_routes", "routes", 0, "id"}) || DeclaresAgentOutput(config, []string{"text"}) {
		t.Fatal(issues)
	}
}
