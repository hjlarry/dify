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

func TestComposerPublishRules(t *testing.T) {
	cases := []struct{ input, problem string }{
		{`{"config_files":[{"name":"a","file_kind":"upload_file","is_missing":true}]}`, "config_asset_missing"},
		{`{"knowledge":{"spaces":[{"name":"docs","id":"a","control_space_id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a","is_missing":true}]}}`, "knowledge_fs_rebind_required"},
		{`{"knowledge":{"sets":[{"id":"local","name":"docs","datasets":[{"id":"8d796332-d7a7-41b0-a221-b8282b684385"}],"query":{"mode":"user_query"},"retrieval":{"mode":"multiple"}}]}}`, "query.value"},
		{`{"env":{"variables":[{"name":"TOKEN"}],"secret_refs":[{"key":"TOKEN"}]}}`, "duplicate env/secret"},
		{`{"env":{"variables":[{"name":"2-bad"}]}}`, "shell identifier"},
		{`{"tools":{"cli_tools":[{"name":"a","id":"same"},{"id":"same","enabled":false}]}}`, "duplicate CLI"},
		{`{"tools":{"cli_tools":[{"name":"a","dangerous":true}]}}`, "acknowledged"},
		{`{"tools":{"cli_tools":[{"name":"a","dangerous":true,"approved":true}]}}`, ""},
		{`{"tools":{"cli_tools":[{"name":"a","pre_authorized":false}]}}`, "not authorized"},
		{`{"tools":{"cli_tools":[{"install":"foo","env":{"variables":[{"name":"X"}]}}]},"env":{"variables":[{"name":"X"}]}}`, "duplicate env/secret"},
		{`{"tools":{"cli_tools":[{"name":"ok","invoke_metadata":{"api_key":"must never appear"}}]}}`, "Plaintext secret"},
		{`{"human":{"contacts":[{"id":"abc","name":"Ada"}]}}`, "human_involvement_not_referenced"},
		{`{"human":{"contacts":[{"id":"abc","name":"Ada"}]},"prompt":{"system_prompt":"[\u00a7human:abc\u00a7]"}}`, ""},
		{`{"prompt":{"system_prompt":"[\u00a7output:foo\u00a7]"}}`, "mention_kind_not_allowed"},
		{`{"prompt":{"system_prompt":"` + strings.Repeat(`[\u00a7tool:echo\u00a7]`, 201) + `"}}`, "mention_limit_exceeded"},
	}
	for i, tc := range cases {
		c, err := parseComposer(t, tc.input, false)
		if err != nil {
			t.Errorf("draft case %d failed: %v", i, err)
			continue
		}
		err = c.ValidatePublish()
		if (err != nil) != (tc.problem != "") || err != nil && (!strings.Contains(err.Error(), tc.problem) || strings.Contains(err.Error(), "must never appear")) {
			t.Errorf("case %d expected %q got %v", i, tc.problem, err)
		}
	}
}
func TestComposerAutomaticFiltering(t *testing.T) {
	for _, field := range []string{"model_config", "metadata_model_config"} {
		input := `{"knowledge":{"sets":[{"id":"a","name":"docs","datasets":[{"id":"db"}],"query":{"mode":"generated_query"},"retrieval":{"mode":"multiple","top_k":3},"metadata_filtering":{"mode":"automatic","` + field + `":{"provider":"unit","name":"mini","mode":"chat"}}}]}}`
		c, err := StoredComposer(input)
		if err != nil {
			t.Fatal(err)
		}
		if err = c.ValidatePublish(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkflowAgentMentionAssets(t *testing.T) {
	c, err := parseComposer(t, `{"prompt":{"system_prompt":"[\u00a7skill:writing:Writer\u00a7][\u00a7file:guide:Guide\u00a7][\u00a7skill:checking:Reviewer\u00a7]"},"config_files":[{"name":"guide","file_id":"15c06a08-7dc0-4f3c-9f35-b86dc8bb286a","file_kind":"upload_file"}]}`, false)
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	work := func() ([]string, error) { calls++; return []string{"writing", "checking"}, nil }
	if err = c.CheckMentionAssets("writer", work); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
	missing := func() ([]string, error) { return []string{"writing"}, nil }
	if err = c.CheckMentionAssets("writer", missing); err == nil || !strings.Contains(err.Error(), "skill_ref_dangling: skill 'Reviewer'") || strings.Contains(err.Error(), "file_ref_dangling") {
		t.Fatal(err)
	}
}
