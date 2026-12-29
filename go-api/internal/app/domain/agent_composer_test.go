package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func parseComposer(t *testing.T, soul string, save bool) (AgentComposer, error) {
	t.Helper()
	var body map[string]any
	dec := json.NewDecoder(strings.NewReader(`{"variant":"agent_app","save_strategy":"save_to_current_version","agent_soul":` + soul + "}"))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		t.Fatal(err)
	}
	return ParseAgentComposer(body, save)
}

func TestComposerEmptyDefaults(t *testing.T) {
	input, err := parseComposer(t, "{}", true)
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]any
	if err = json.Unmarshal(initialAgentConfig, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(input.Soul, want) {
		for k, v := range want {
			if !reflect.DeepEqual(input.Soul[k], v) {
				t.Errorf("%s got %#v want %#v", k, input.Soul[k], v)
			}
		}
	}
}

func TestComposerValidation(t *testing.T) {
	for _, raw := range []string{
		`{"unexpected":true}`,
		`{"tools":{"dify_tools":[{"provider_type":"builtin","provider_id":"xy","tool_name":"x"}]}}`,
		`{"tools":{"dify_tools":[{"provider_type":"api","provider_id":"xy","runtime_parameters":{"api-key":"not-stored"}}]}}`,
		`{"tools":{"dify_tools":[{"provider_type":"api","provider_id":"xy","runtime_parameters":{"app":{"app_id":"a","inputs":{"credential":false}}}}]}}`,
		`{"config_files":[{"name":"../bad","file_kind":"tool_file","file_id":"x"}]}`,
		`{"call_agents":[{"agent_id":"not-a-uuid","kind":"dify"}]}`,
		`{"call_agents":[{"agent_id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a","kind":"dify"},{"agent_id":"15c06a087dc04f3c9f35b86dc8bb286a","kind":"external"}]}`,
		`{"knowledge":{"spaces":[{"id":"db","name":"  ","control_space_id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a"}]}}`,
	} {
		if _, err := parseComposer(t, raw, true); err == nil {
			t.Fatal("invalid draft accepted", raw)
		}
	}
	const valid = `{"tools":{"cli_tools":[{"name":"cat"}],"dify_tools":[{"provider_type":"api","provider_name":"xy","legacy":"ignore","tool_parameters":{"app":{"type":"app-selector","app_id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a","inputs":{"n":9007199254740993}}}}]},"config_files":[{"name":"A.txt","is_missing":true,"file_kind":"upload_file","file_id":null}]}`
	for _, save := range []bool{false, true} {
		c, err := parseComposer(t, valid, save)
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Config.Tools.CLI) != 1 || len(text(c.Config.Tools.CLI[0]["id"])) == 12 != save || len(c.ToolApps) != 1 {
			t.Fatal(c)
		}
		raw, err := c.MergeDraft("{}", true)
		if err != nil || strings.Contains(raw, "ignore") || strings.Contains(raw, "app-selector") || !strings.Contains(raw, "9007199254740993") || !strings.Contains(raw, `"provider_id":"xy"`) {
			t.Fatal(raw, err)
		}
	}
}

func TestComposerBuildGuard(t *testing.T) {
	const current = `{"call_agents":[{"agent_id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a","kind":"dify"}],"allow_temporary_agents":true,"prompt":{"system_prompt":"[\u00a7agent:one\u00a7]"},"config_files":[{"name":"A","file_kind":"tool_file","file_id":"a"}]}`
	for _, body := range []string{`{"call_agents":[]}`, `{"allow_temporary_agents":false}`, `{"prompt":{"system_prompt":""}}`, `{"prompt":{"system_prompt":"[\u00a7agent:two\u00a7]"}}`} {
		c, err := parseComposer(t, body, true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = c.MergeDraft(current, true); err == nil {
			t.Fatal(body)
		}
	}
	c, err := parseComposer(t, `{"prompt":{"system_prompt":"Begin [\u00a7agent:one\u00a7] now"}}`, true)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.MergeDraft(current, true)
	if err != nil || !strings.Contains(raw, "Begin") || !strings.Contains(raw, `"allow_temporary_agents":true`) || !strings.Contains(raw, `"file_id":"a"`) {
		t.Fatal(raw, err)
	}
}
