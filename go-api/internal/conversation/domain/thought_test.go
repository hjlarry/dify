package domain

import (
	"encoding/json"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func TestRepeatedToolCalls(t *testing.T) {
	thought := Thought{ID: "thought", Text: "search"}
	first, second := "1", "2"
	calls := []ToolCall{
		{ID: "dup", Name: "find", Input: json.RawMessage(`{"q":"one"}`), Output: &first, Meta: provider.Object{}},
		{ID: "dup", Name: "find", Input: json.RawMessage(`{"q":"two"}`), Output: &second, Meta: provider.Object{}},
		{Name: "read", Input: json.RawMessage("null"), Meta: provider.Object{}},
	}
	if err := thought.SetCalls(calls); err != nil {
		t.Fatal(err)
	}
	if thought.Tool != "find;find;read" || thought.Input != `{"find":{"q":"two"},"read":null}` || thought.Observation != `{"find":"2"}` || thought.Process == "" {
		t.Fatal(thought)
	}
	messages := thought.Prompts()
	if len(messages) != 4 || messages[0]["content"] != "search" || messages[1]["content"] != "1" || messages[2]["content"] != "2" || messages[3]["content"] != "" {
		t.Fatal(messages)
	}
	tools := messages[0]["tool_calls"].([]provider.Object)
	if len(tools) != 3 || tools[0]["id"] != "dup" || tools[1]["id"] != "3d52b240-c4e8-54ab-927f-0fe0ed6beea3" || tools[0]["function"].(provider.Object)["arguments"] != `{"q": "one"}` {
		t.Fatal(tools)
	}
	for i, tool := range tools {
		if messages[i+1]["tool_call_id"] != tool["id"] || tool["id"] == "" {
			t.Fatal(tool, messages)
		}
	}
	original := thought.Process
	for _, bad := range []string{"", `{"fc_tool_calls_v1":null}`, strings.Replace(original, "read", "other", 1), strings.Replace(original, `"output":"1",`, "", 1), strings.Replace(original, `"input":`, `"extra":0,"input":`, 1), strings.Replace(original, `"meta":{}`, `"meta":null`, 1)} {
		thought.Process = bad
		reply := thought.Prompts()
		if len(reply) != 4 || reply[1]["content"] != "2" || reply[2]["content"] != "2" || reply[1]["tool_call_id"] != "e23fe581-ff8d-5d6b-8efd-5c5002dc771c" {
			t.Fatal(bad, reply)
		}
	}
}

func TestClassicThoughtFallback(t *testing.T) {
	t1 := Thought{ID: "thought", Tool: "find;read", Input: "malformed", Observation: `{"find":{"result":"text"},"read":"ok"}`}
	calls := t1.Calls()
	if len(calls) != 2 || string(calls[0].Input) != "{}" || *calls[0].Output != `{"result":"text"}` || *calls[1].Output != "ok" {
		t.Fatal(calls)
	}
	if err := t1.SetCalls(calls); err != nil || t1.Process != "" {
		t.Fatal(t1, err)
	}
	noTool := Thought{Text: "hello"}
	if got := noTool.Prompts(); len(got) != 1 || got[0]["content"] != "hello" || got[0]["tool_calls"] != nil {
		t.Fatal(got)
	}
}

func TestLegacyAgentLogValues(t *testing.T) {
	legacy := Thought{Tool: "a;b", Input: `{"a":{"id":9007199254740993}}`, Observation: `{"a":"first","b":null}`, Process: `{"fc_tool_calls_v1":[{"tool_name":"wrong"}]}`,
		Meta: provider.Object{"b": provider.Object{"error": "retry", "tool_config": provider.Object{"tool_provider": "saved"}}}}
	calls := legacy.LoggedCalls(map[string]provider.ToolRef{"b": {Kind: "api", ID: "replacement"}})
	if len(calls) != 2 || calls[0].Fields["tool_output"] != "first" || calls[1].Fields["tool_output"] != nil || calls[1].Fields["status"] != "error" ||
		calls[1].Source != (provider.ToolRef{Kind: "api", ID: "saved"}) {
		t.Fatal(calls)
	}
	a, _ := json.Marshal(calls[0].Fields["tool_input"])
	b, _ := json.Marshal(calls[1].Fields["tool_input"])
	if string(a) != `{"id":9007199254740993}` || string(b) != "{}" {
		t.Fatal(string(a), string(b))
	}
	legacy.Input, legacy.Observation = "malformed", "plain"
	for _, call := range legacy.LoggedCalls(nil) {
		if len(call.Fields["tool_input"].(provider.Object)) != 0 || call.Fields["tool_output"] != "plain" {
			t.Fatal(call)
		}
	}
}
