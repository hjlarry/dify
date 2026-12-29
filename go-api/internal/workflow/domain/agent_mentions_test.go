package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestAgentMentions(t *testing.T) {
	const id = "45c6a75d-7979-43b8-80b6-ba63f6893512"
	const agent = "[\u00a7agent:" + id + ":output\u00a7]"
	const markers = agent + "[\u00a7agent:old:output\u00a7]\u00a7output:xyz:alt\u00a7[\u00a7agent:\u00a7][\u00a7file:spec:one:two\u00a7]"
	parsed, invalid := PromptMentions(markers)
	want := []PromptMention{{"agent", id, "output"}, {"output", "agent", "old"}, {"output", "xyz", "alt"}, {"file", "spec", "one:two"}}
	if !slices.Equal(parsed, want) || !slices.Equal(invalid, []string{"[\u00a7agent:\u00a7]"}) || !slices.Equal(AgentMentionTokens(markers), []string{agent, "[\u00a7agent:\u00a7]"}) {
		t.Fatal(parsed, invalid)
	}
	expanded := ExpandAgentPrompt(markers, func(kind, id string) string {
		if kind == "agent" {
			return "helper"
		}
		return ""
	})
	if expanded != "helperoldaltagent:one:two" {
		t.Fatal(expanded)
	}
	long := strings.Repeat("字", 256)
	if m, bad := PromptMentions("[\u00a7knowledge:x:" + long + "\u00a7]"); len(m) != 0 || len(bad) != 1 {
		t.Fatal(m, bad)
	}
	if got := ExpandAgentPrompt("[\u00a7knowledge:x:"+long+"\u00a7]", nil); got != strings.Repeat("字", 255) {
		t.Fatal(got)
	}
}

func TestAgentMentionResolver(t *testing.T) {
	s, err := DecodeAgentConfig(`{"tools":{"cli_tools":[{"id":"short","name":"helper"}],"dify_tools":[{"provider":"docs","plugin_id":"p"}]},"knowledge":{"spaces":[{"id":"db","name":"Manual"}]},"human":{"contacts":[{"contact_id":"person","channel":"email","name":"Ada"}]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := ExpandAgentPrompt("[\u00a7tool:p/docs/*\u00a7], [\u00a7cli_tool:short\u00a7], [\u00a7knowledge:db\u00a7], [\u00a7human:person\u00a7], [\u00a7custom:abc:missing\u00a7]", s.ResolveMention); got != "all docs tools, helper, Manual, EMAIL · Ada, missing" {
		t.Fatal(got)
	}
}
