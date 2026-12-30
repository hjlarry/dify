package domain_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/langgenius/dify/go-api/internal/app/domain"
)

func TestPluginDependencies(t *testing.T) {
	const raw = `{"workflow":{"environment_variables":[{"value_type":"llm","name":"primary","value":{"provider":"acme/chat/llm"}}],"graph":{"nodes":[
 {"data":{"type":"llm","model":{"provider":"old"},"model_selector":["env","primary"]}},
 {"data":{"type":"question-classifier","model":{"provider":"acme/chat/llm"}}},
 {"data":{"type":"parameter-extractor","model":{"provider":"openai"}}},
 {"data":{"type":"knowledge-retrieval","retrieval_mode":"multiple","multiple_retrieval_config":{"reranking_mode":"weighted_score","weights":{"vector_setting":{"embedding_provider_name":"emb"}}}}},
 {"data":{"type":"tool","provider_type":"builtin","provider_id":"jina"}},
 {"data":{"type":"tool","provider_type":"workflow","provider_id":"local"}},
 {"data":{"type":"tool","provider_type":"mcp","provider_id":"server"}},
 {"data":{"type":"trigger-plugin","plugin_id":"maker/events"}},
 {"data":{"type":"agent","agent_strategy_provider_name":"lab/strategy","agent_parameters":{"tools":{"value":[{"provider_type":"builtin","provider_id":"lab/tools/tool"},{"provider_type":"api","provider_id":"other"}]}}}},
 {"data":{"type":"agent","agent_node_kind":"dify_agent","agent_strategy_provider_name":"not/a-plugin"}}
 ]}}}`
	var doc domain.Document
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		t.Fatal(err)
	}
	if ids := doc.PluginIDs(); !slices.Equal(ids, []string{"acme/chat", "lab/strategy", "lab/tools", "langgenius/emb", "langgenius/jina_tool", "langgenius/openai", "maker/events"}) {
		t.Fatal(ids)
	}
	for _, v := range []string{"", "0.1.2", "0.1.5", "0.1.6", "0.2.0", "1.0.0"} {
		r := domain.NewImport("")
		if err := r.CheckVersion(v, false); err != nil || r.LegacyDependencies != (v == "" || v == "0.1.2" || v == "0.1.5") {
			t.Fatal(v, err)
		}
	}
}

func TestModelAndToolGoogleDependencies(t *testing.T) {
	doc := domain.Document{Model: map[string]any{"model": map[string]any{"provider": "google"}, "agent_mode": map[string]any{"tools": []any{map[string]any{"provider_type": "builtin", "provider_id": "google"}}}}}
	if ids := doc.PluginIDs(); !slices.Equal(ids, []string{"langgenius/gemini", "langgenius/google"}) {
		t.Fatal(ids)
	}
}

func TestWorkflowAgentPackageDependencies(t *testing.T) {
	soul := map[string]any{"model": map[string]any{"model_provider": "lab/assistant/domestic", "credential_ref": "not-a-plugin"}}
	d := domain.Document{Workflow: &domain.WorkflowDocument{}, Agents: map[string]any{
		"agent_1": domain.AgentPackage{Soul: soul},
		"agent_2": map[string]any{"soul": soul},
		"agent_3": map[string]any{"soul": map[string]any{"model": map[string]any{"model_provider": "openai"}}},
	}}
	if got := d.PluginIDs(); !slices.Equal(got, []string{"lab/assistant", "langgenius/openai"}) {
		t.Fatal(got)
	}
}
