package domain

import (
	"testing"

	"github.com/google/uuid"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

// spec: agent-v2-composer/research-requires-an-agent-knowledge-base
func TestAgentResearchSpace(t *testing.T) {
	lookup := func(kind, id string) (provider.AgentCatalog, error) {
		if kind != "builtin" || id != "knowledge_fs" {
			t.Fatal(kind, id)
		}
		return provider.AgentCatalog{Actions: []provider.AgentAction{{Name: "create_research_task", Parameters: []provider.AgentParameter{{Name: "resource", Form: "form", Required: true}, {Name: "query", Form: "llm", Required: true}}}}}, nil
	}
	for _, action := range []string{"", "create_research_task"} {
		for _, state := range []string{"none", "missing", "available"} {
			tool := map[string]any{"provider_type": "builtin", "provider_id": "knowledge_fs", "credential_type": "unauthorized"}
			if action != "" {
				tool["tool_name"] = action
			}
			soul := map[string]any{"tools": map[string]any{"dify_tools": []any{tool}}}
			if state != "none" {
				soul["knowledge"] = map[string]any{"spaces": []any{map[string]any{"id": "one", "control_space_id": uuid.NewString(), "name": "notes", "is_missing": state == "missing"}}}
			}
			c, err := ParseAgentComposer(map[string]any{"variant": "agent_app", "save_strategy": "save_to_current_version", "agent_soul": soul}, false)
			if err != nil {
				t.Fatal(action, state, err)
			}
			got := c.CheckTools(lookup)
			if state == "available" {
				if got.Result != "success" || len(got.Issues) != 0 {
					t.Fatal(got)
				}
			} else if len(got.Issues) != 1 || got.Issues[0].Code != "agent_tool_knowledge_space_required" {
				t.Fatal(action, state, got)
			}
		}
	}
}
