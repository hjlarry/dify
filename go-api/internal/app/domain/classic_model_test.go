package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func classicInput(t *testing.T, fields string) map[string]any {
	t.Helper()
	var out map[string]any
	dec := json.NewDecoder(strings.NewReader(`{"model":{"provider":"openai","name":"m","mode":"ignored","completion_params":{"custom":"true"}},` + fields + `}`))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestClassicModel(t *testing.T) {
	c, err := ParseClassicModel(classicInput(t, `
    "unknown":"omit",
    "user_input_form":[{"select":{"label":"Pick","variable":"城市","options":["red"],"max_length":"10","required":"yes","default":"red"}}],
    "retriever_resource":{"enabled":1},
    "agent_mode":{"strategy":"function_call","enabled":"true","tools":[{"provider_type":"api","provider_id":"search","tool_name":"lookup","tool_parameters":{"enabled":"false","max_length":"14"}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if provider, name := c.Selection(); provider != "openai" || name != "m" {
		t.Fatal(provider, name)
	}
	if err = c.Normalize("agent-chat", "langgenius/openai/openai", "chat"); err != nil {
		t.Fatal(err)
	}
	model := obj(c["model"])
	params := obj(model["completion_params"])
	if model["mode"] != "chat" || model["provider"] != "langgenius/openai/openai" || len(params["stop"].([]any)) != 0 || params["custom"] != "true" || c["unknown"] != nil {
		t.Fatal(c)
	}
	agent := obj(c["agent_mode"])
	tool := obj(entries(agent["tools"])[0])
	args := obj(tool["tool_parameters"])
	if agent["enabled"] != true || tool["enabled"] != false || args["enabled"] != "false" || args["max_length"] != "14" {
		t.Fatal(tool)
	}
	field := obj(obj(entries(c["user_input_form"])[0])["select"])
	if field["required"] != true || field["max_length"] != int64(10) || obj(c["retriever_resource"])["enabled"] != true {
		t.Fatal(field)
	}
	if c["prompt_type"] != "simple" || c["pre_prompt"] != "" || obj(c["dataset_configs"])["retrieval_model"] != "single" {
		t.Fatal(c)
	}
}

func TestClassicPromptValidation(t *testing.T) {
	for _, raw := range []string{
		`"agent_mode":{"tools":[{}]}`, `"agent_mode":{"strategy":"cot"}`, `"agent_mode":{"tools":[{"dataset":{"id":"invalid"}}]}`,
		`"user_input_form":[{"text-input":{"variable":"1x","label":"x"}}]`,
		`"user_input_form":[{"select":{"variable":"x","label":"Select","default":"missing"}}]`,
		`"prompt_type":"advanced","chat_prompt_config":{"prompt":[{"text":"missing role"}]}`,
		`"prompt_type":"advanced"`, `"retriever_resource":{"enabled":2}`,
		`"suggested_questions_after_answer":{"prompt":"` + strings.Repeat("问", 1001) + `"}`,
		`"sensitive_word_avoidance":{"enabled":true}`,
	} {
		c, err := ParseClassicModel(classicInput(t, raw))
		if err == nil {
			err = c.Normalize("agent-chat", "p", "chat")
		}
		if err == nil {
			t.Errorf("accepted %.100s", raw)
		}
	}
	c, err := ParseClassicModel(classicInput(t, `"prompt_type":"advanced","completion_prompt_config":{"prompt":{"text":"write"},"conversation_histories_role":{"user_prefix":"","assistant_prefix":""}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Normalize("chat", "p", "completion"); err != nil {
		t.Fatal(err)
	}
	roles := obj(obj(c["completion_prompt_config"])["conversation_histories_role"])
	if roles["user_prefix"] != "Human" || roles["assistant_prefix"] != "Assistant" {
		t.Fatal(roles)
	}
	obj(c["model"])["completion_params"] = map[string]any{"stop": []any{"a", "b", "c", "d", "e"}}
	if err = c.Normalize("chat", "p", "completion"); err == nil {
		t.Fatal("five stop sequences accepted")
	}
}
