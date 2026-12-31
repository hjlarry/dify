package domain

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestAgentSettings(t *testing.T) {
	const declaration = `{"parameters":[
 {"name":"skip","type":"string","form":"llm","required":true},
 {"name":"needed","type":"string","form":"form","required":true,"show_on":[{"variable":"mode","value":"advanced"}]},
 {"name":"mode","type":"select","form":"form","default":"advanced","options":[{"value":"simple"},{"value":"advanced"}]},
 {"name":"color","type":"select","form":"form","multiple":true,"required":true,"options":[{"value":"red"},{"value":"blue","show_on":[{"variable":"mode","value":"advanced"}]}]},
 {"name":"role","type":"dynamic-select","form":"form","required":true},
 {"name":"when","type":"date-range","form":"form"},
 {"name":"credential","type":"secret-input","form":"form"},
 {"name":"app","type":"app-selector","form":"form"}
 ]}`
	var action AgentAction
	if err := json.Unmarshal([]byte(declaration), &action); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		input Object
		want  []SettingProblem
	}{
		{nil, []SettingProblem{{"agent_tool_runtime_parameter_missing", "needed"}, {"agent_tool_options_pending", "role"}, {"agent_tool_runtime_parameter_missing", "role"}}},
		{Object{"mode": "simple", "color": "blue", "role": "chosen", "credential": "x", "app": Object{"app_id": " "}}, []SettingProblem{{"agent_tool_option_invalid", "color"}, {"agent_tool_options_pending", "role"}, {"agent_tool_parameter_unsupported", "credential"}, {"agent_tool_selector_invalid", "app"}}},
		{Object{"needed": false, "color": " red, blue ", "role": "chosen", "when": Object{"start": "2024-02-29", "end": "2024-01-31"}}, []SettingProblem{{"agent_tool_options_pending", "role"}, {"agent_tool_config_invalid", "when"}}},
		{Object{"mode": "simple", "role": "chosen", "when": "2024-02-29"}, []SettingProblem{{"agent_tool_options_pending", "role"}}},
	} {
		if got := action.CheckSettings(tc.input); !slices.Equal(got, tc.want) {
			t.Fatalf("got %v want %v", got, tc.want)
		}
	}
}

// spec: agent-v2-composer/check-a-required-selection
func TestAgentRequiredSelection(t *testing.T) {
	var action AgentAction
	if err := json.Unmarshal([]byte(`{"parameters":[{"name":"model","type":"select","form":"form","required":true,"options":[{"value":"available"}]}]}`), &action); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		value, fallback any
		want            string
	}{{nil, "retired", "agent_tool_default_invalid"}, {"retired", "available", "agent_tool_option_invalid"}, {"available", "retired", ""}, {nil, nil, ""}, {"  ", "available", "agent_tool_runtime_parameter_missing"}} {
		action.Parameters[0].Default = tc.fallback
		got := action.CheckSettings(Object{"model": tc.value})
		if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || got[0] != (SettingProblem{tc.want, "model"})) {
			t.Fatal(tc, got)
		}
	}
}
