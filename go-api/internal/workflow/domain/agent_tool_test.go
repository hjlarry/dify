package domain

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestNativeToolExpansion(t *testing.T) {
	var soul AgentSoul
	if err := json.Unmarshal([]byte(`{"tools":{"dify_tools":[
 {"enabled":false,"provider_type":"builtin","provider_id":"disabled"},
 {"provider_type":"mcp","provider_id":"row","credential_ref":{"id":"a"},"runtime_parameters":{"ignored":"value"}},
 {"provider_type":"mcp","provider_id":"srv","credential_ref":{"id":"b"},"tool_name":"lookup","max_calls_per_run":2,"runtime_parameters":{"depth":3}},
 {"provider_type":"plugin","plugin_id":"acme/demo","provider":"demo","tool_name":"echo","credential_id":"c","tool_parameters":{"app":{"type":"app-selector","app_id":"x"}}}
 ]}}`), &soul); err != nil {
		t.Fatal(err)
	}
	calls := 0
	tools, err := soul.AgentTools(func(t AgentTool) (AgentOperations, error) {
		calls++
		return AgentOperations{ID: "srv", Names: []string{"lookup", "second", "third"}}, nil
	})
	if err != nil || len(tools) != 4 || calls != 1 || tools[0].Name != "second" || tools[0].ID != "srv" || tools[0].Credential != "a" || len(tools[1].Parameters) != 0 || tools[1].Name != "third" || tools[2].Name != "lookup" || tools[2].Maximum == nil || *tools[2].Maximum != 2 || tools[2].Parameters["depth"] != json.Number("3") || tools[2].Credential != "b" || tools[3].ID != "acme/demo/demo" || tools[3].Credential != "c" || tools[3].Parameters["app"].(map[string]any)["type"] != nil {
		t.Fatal(tools, err, calls)
	}
}

func TestNativeToolInvalid(t *testing.T) {
	for _, src := range []string{
		`[{"provider_type":"mcp","provider_id":"x","credential_type":"unauthorized","max_calls_per_run":1}]`,
		`[{"provider_type":"mcp","provider_id":"x","tool_name":"test"}]`,
		`[{"provider_type":"api","provider_id":"x","tool_name":"test","max_calls_per_run":0}]`,
		`[{"provider_type":"api","provider_id":"x","tool_name":"test","name":"rename"}]`,
		`[{"provider_type":"api","provider_id":"x","tool_name":"test"},{"provider_type":"workflow","provider_id":"y","tool_name":"test"}]`,
		`[{"provider_type":"dataset-retrieval","provider_id":"y","tool_name":"test"}]`,
	} {
		var s AgentSoul
		if err := json.Unmarshal([]byte(src), &s.Tools.Dify); err != nil {
			t.Fatal(err)
		}
		if _, err := s.AgentTools(nil); !errors.Is(err, ErrAgentRequest) {
			t.Fatal(src, err)
		}
	}
}
