package nodes_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
)

func sampleCapture(t *testing.T) domain.TemporaryPlan {
	t.Helper()
	type m = engine.Fields
	s := domain.AgentSoul{Temporary: true, Note: "PRIVATE_NOTE", Model: domain.AgentModel{Plugin: "langgenius/demo", Provider: "demo", Model: "test-chat"}}
	s.Prompt.System = "PRIVATE_PROMPT"
	s.Files = []domain.AgentAsset{{Name: "PRIVATE_FILE"}}
	s.Skills = []domain.AgentAsset{{Name: "doc", Description: "Review", ID: "4e70657b-285d-465c-8f83-8decef626b18"}, {Name: "PRIVATE_MISSING", Missing: true}}
	session := domain.AgentSession{SnapshotID: "283d54e2-4499-416c-b0ae-c14a43b27102", Snapshot: m{"PRIVATE_HISTORY": 1}}
	cfg, _ := nodes.NativeConfig(s, "example", session.SnapshotID)
	shell, err := nodes.NativeShell(s, "")
	if err != nil {
		t.Fatal(err)
	}
	res := nodes.NativeResources{Config: cfg, Shell: shell, Tools: m{"credentials": "PRIVATE_KEY"}}
	r := nodes.NativeRequest{Session: session, Soul: s, InvokeFrom: "service-api", Resources: res}
	model := domain.AgentLayer{Name: "llm", Config: m{"execution_context": "execution_context", "plugin_id": s.Model.Plugin, "model_provider": s.Model.Provider, "model": s.Model.Model, "model_settings": s.Model.ModelSettings(), "context_window_tokens": nil, "supported_modalities": []string{}}}
	p, err := r.Capture(m{"agent_mode": "agent_app", "conversation_id": "PRIVATE_CHAT"}, model, false)
	if err != nil || model.Config["execution_context"] != "execution_context" {
		t.Fatal(err)
	}
	return p
}

func TestTemporaryPlanScope(t *testing.T) {
	p := sampleCapture(t)
	b, err := json.Marshal(p.Data)
	if err != nil || strings.Contains(string(b), "PRIVATE") || !strings.Contains(string(b), "4e70657b") ||
		!strings.Contains(string(b), `"model_settings":{}`) || !strings.Contains(string(b), `"tools":[]`) || !strings.Contains(string(b), `"knowledge_spaces":[]`) {
		t.Fatal("unexpected temporary plan", err)
	}
	if _, err := (nodes.NativeRequest{}).Capture(nil, domain.AgentLayer{}, false); err == nil {
		t.Fatal("opt-out produced a plan")
	}
}
