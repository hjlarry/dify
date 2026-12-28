package domain

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

func classic(t *testing.T) Direct {
	t.Helper()
	var d Direct
	if err := d.Configure([]byte(promptConfig)); err != nil {
		t.Fatal(err)
	}
	d.Mode, d.Query = "agent-chat", "杭州？"
	d.Values = provider.Object{"name": "小王"}
	d.Config.Agent = json.RawMessage(`{"enabled":true,"strategy":"react","max_iteration":1,"tools":[{"provider_id":"a","provider_type":"builtin","tool_name":"find","enabled":true},{"tool_name":"other","enabled":false},{"dataset":{"enabled":true}}]}`)
	return d
}

func TestClassicModelStrategy(t *testing.T) {
	d := classic(t)
	p, err := d.AgentPlan(provider.Object{"features": []any{"multi-tool-call", "vision"}}, "chat")
	if err != nil || !p.Function || p.Stream || !p.Vision || p.Rounds() != 2 || len(p.Tools) != 1 || p.Tools[0].Name != "find" {
		t.Fatal(p, err)
	}
	media := []any{provider.Object{"type": "image", "data": "private"}, provider.Object{"type": "text", "data": d.Query}}
	r := AgentRound{Index: 1, Query: media, Tools: []provider.Object{{"name": "find"}}}
	req, err := p.Request(d, r)
	if err != nil || req.Stream || len(req.Tools) != 1 || len(req.Messages) != 2 || req.Messages[0]["content"] != "请称呼我 小王\n" || len(req.Messages[1]["content"].([]any)) != 2 {
		t.Fatal(req, err)
	}
	r.Current = []provider.Object{{"role": "assistant", "tool_calls": []provider.Object{{"id": "id"}}, "opaque_body": "continuation"}, {"role": "tool", "content": "ok"}, {"role": "user", "name": "knowledge_retrieval", "content": media}}
	r.Index++
	req, err = p.Request(d, r)
	if err != nil || req.Tools == nil || len(req.Tools) > 0 || req.Messages[1]["content"] != "[image]\n杭州？" || req.Messages[2]["opaque_body"] != "continuation" || len(req.Messages[4]["content"].([]any)) != 2 {
		t.Fatal(req, err)
	}
	saved := SavedPrompts("chat", req.Messages)
	if saved[2]["opaque_body"] != nil || saved[2]["tool_calls"] == nil {
		t.Fatal(saved)
	}
	d.Config.Agent = json.RawMessage(`{"enabled":true,"strategy":"function_call","max_iteration":120}`)
	p, err = d.AgentPlan(provider.Object{"features": []string{"stream-tool-call"}}, "chat")
	if err != nil || !p.Stream || !p.Function || p.Rounds() != 100 {
		t.Fatal(p, err)
	}
}
func TestReactPrompts(t *testing.T) {
	d := classic(t)
	p, err := d.AgentPlan(nil, "chat")
	if err != nil || p.Function || !p.Stream {
		t.Fatal(p, err)
	}
	r := AgentRound{Index: 1, Query: d.Query, Tools: []provider.Object{{"name": "find"}}}
	req, err := p.Request(d, r)
	if err != nil || len(req.Tools) != 0 || !slices.Equal(req.Stop, []string{"END", "Observation"}) || len(req.Messages) != 2 {
		t.Fatal(req, err)
	}
	system := req.Messages[0]["content"].(string)
	for _, s := range []string{"请称呼我 小王", `"Final Answer" or find`, `[{"name": "find"}]`} {
		if !strings.Contains(system, s) {
			t.Fatal(system)
		}
	}
	a := Action{Name: "find", Input: json.RawMessage(`{"q":"x"}`)}
	r.Index++
	r.Scratch = Scratchpad("plan", a.JSON(), "ok")
	req, err = p.Request(d, r)
	if err != nil || len(req.Messages) != 4 || req.Messages[2]["content"] != r.Scratch || req.Messages[3]["content"] != "continue" || strings.Contains(req.Messages[0]["content"].(string), `"name": "find"`) {
		t.Fatal(req, err)
	}
	r.Current = []provider.Object{{"role": "assistant", "opaque_body": "state"}, {"role": "user", "content": "Observation: ok\n\ncontinue"}}
	req, err = p.Request(d, r)
	if err != nil || req.Messages[2]["opaque_body"] != "state" {
		t.Fatal(req, err)
	}
	d.Config.Agent = json.RawMessage(`{"enabled":true,"strategy":"cot","prompt":{"first_prompt":"{{instruction}}/{{historic_messages}}/{{query}}/{{agent_scratchpad}}"}}`)
	p, err = d.AgentPlan(nil, "completion")
	if err != nil {
		t.Fatal(err)
	}
	r.History = []provider.Object{{"role": "user", "content": "Hi"}, {"role": "assistant", "content": "Yes"}}
	req, err = p.Request(d, r)
	if err != nil || len(req.Messages) != 1 || req.Messages[0]["content"] != "请称呼我 小王/Question: Hi\n\nYes\n\n/Question: 杭州？/"+r.Scratch {
		t.Fatal(req, err)
	}
}
