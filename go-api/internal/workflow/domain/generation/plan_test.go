package generation

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestGenerationPlan(t *testing.T) {
	const answer = `{"app_name":" Inbox ","icon":" 📮 ","mode":" WORKFLOW ","nodes":[{"id":"s","node_type":"start","label":"Input","config":{"private":true}},{"id":"c","node_type":"code"},{"id":"end","node_type":"answer"}],"edges":[{"source":"s","target":"c"},{"source":"c","target":"end"}],"start_inputs":[{"variable":"","label":"skip"},{"variable":"q","secret":"private"}],"node_outputs":{"s":["ignored"],"c":[" a ","b","a","bad.name","1bad"],"absent":["ignored"]},"description":"literal <think>code</think>"}`
	raw, e := ModelObject("Planner", "  <think>{\"nodes\":[]}</think>\n<THINK a=\"x\">[1,2]</THINK>\n~~~json\n"+answer+"\n~~~")
	if e != nil {
		t.Fatal(e)
	}
	p, e := ParsePlan("auto", raw)
	if e != nil || p.Mode != "workflow" || p.AppName != "Inbox" || p.Icon != "📮" || len(p.Outputs) != 1 || strings.Join(p.Outputs["c"], ",") != "a,b" {
		t.Fatal(p, e)
	}
	if explicit, e := ParsePlan("advanced-chat", raw); e != nil || explicit.Mode != "advanced-chat" {
		t.Fatal(explicit.Mode, e)
	}
	delete(raw, "mode")
	p, e = ParsePlan("auto", raw)
	if e != nil || p.Mode != "advanced-chat" {
		t.Fatal(p, e)
	}
	data, _ := json.Marshal(p.Event())
	if strings.Contains(string(data), "private") || !strings.Contains(string(data), `"start_inputs":[{"label":"","type":"","variable":"q"}]`) || p.Description != "literal <think>code</think>" {
		t.Fatal(string(data))
	}
}

func TestPlanRejections(t *testing.T) {
	for _, s := range []string{`<think>{"fake":true}`, "[1]", "none", "1", "false", "null"} {
		if _, e := ModelObject("Planner", s); e == nil || e.Code != "INVALID_JSON" {
			t.Fatal(s, e)
		}
	}
	for _, s := range []string{`{}`, `{"nodes":[1]}`, `{"nodes":[{"id":"x","node_type":"loop-start"}]}`, `{"nodes":[{"id":"x","node_type":"iteration-start"}]}`, `{"nodes":[{"id":"x","node_type":"llm"},{"id":"x","node_type":"end"}]}`, `{"nodes":[{"id":"x","node_type":"llm"}],"edges":[]}`, `{"nodes":[{"id":"x","node_type":"start"}],"edges":[{"source":"x","target":"ghost"}]}`} {
		raw, e := ModelObject("Planner", s)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = ParsePlan("auto", raw); e == nil || e.Code != "INVALID_SCHEMA" {
			t.Fatal(s, e)
		}
	}
	p, e := ParsePlan("auto", Object{"nodes": []any{}, "mode": "workflow"})
	if e == nil || e.Code != "EMPTY_PLAN" || p.Mode != "workflow" {
		t.Fatal(p, e)
	}
	result := Failed("auto", *e, Issue{Code: "MODEL_ERROR", Detail: "model unavailable"})
	if *result.Mode != "advanced-chat" || result.Graph.Nodes == nil || result.Graph.Edges == nil || result.Error != "Planner returned no nodes; model unavailable" {
		t.Fatal(result)
	}
}
