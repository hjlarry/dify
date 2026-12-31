package fragment

import (
	"fmt"
	"strings"
	"testing"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/domain/generation"
)

func TestCanvasModelDiscovery(t *testing.T) {
	s, err := NewSession(Request{}, EditorOptions{Model: Model{"base", "m"}}, Resolver{})
	if err != nil {
		t.Fatal(err)
	}
	models := []Object{
		{"model": "off", "status": "disabled"},
		{"model": "deprecated", "status": "active", "deprecated": true},
		{"model": "completion", "status": "active", "model_properties": Object{"mode": "completion"}},
	}
	for i := range 32 {
		models = append(models, Object{"model": fmt.Sprintf("model%02d", i), "status": "active", "features": []string{"tool-call"}})
	}
	providers := []Object{{"provider": "provider", "models": models}}
	first := s.ListModels(providers, " PROVIDER ", 0)
	if first["total"] != 32 || first["next_offset"] != 30 || len(s.Resolver.Models) != 31 {
		t.Fatal(first)
	}
	op := Operation{Kind: "llm", ID: "node", Config: Object{"model": Object{"provider": "provider", "name": "model30"}}}
	if _, _, err := s.Accept([]Operation{op}); err == nil {
		t.Fatal("allowed a model outside returned page")
	}
	last := s.ListModels(providers, "", 30)
	if last["next_offset"] != nil || len(last["models"].([]Object)) != 2 {
		t.Fatal(last)
	}
	if _, _, err := s.Accept([]Operation{op}); err != nil {
		t.Fatal(err)
	}
	other, _ := NewSession(Request{}, EditorOptions{}, Resolver{})
	if len(other.Resolver.Models) != 0 {
		t.Fatal("shared discoveries")
	}
}

// spec: workflow-point-and-talk/bind-typed-tool-parameters-with-credential-awareness
// spec: workflow-point-and-talk/keep-platform-managed-secrets-outside-model-context
func TestCanvasInstalledTools(t *testing.T) {
	tools := []provider.AuthoringTool{{Provider: "weather", Kind: "builtin", Name: "forecast", Label: "Forecast", NeedsCredentials: true, Parameters: []Object{
		{"name": "query", "type": "string", "form": "llm", "required": true},
		{"name": "pin", "type": "secret-input", "form": "form", "default": "canary"},
		{"name": "days", "type": "number", "form": "form", "default": 3},
	}}}
	matches := generation.SearchInstalled(tools, "WEATHER")
	if len(matches) != 1 || !strings.Contains(matches[0], "Credentials: required") || strings.Contains(matches[0], "canary") {
		t.Fatal(matches)
	}
	s, _ := NewSession(Request{}, EditorOptions{}, Resolver{})
	op := Operation{Kind: "tool", ID: "w", Provider: "weather", Tool: "forecast"}
	installed := func() []provider.AuthoringTool { return tools }
	d, err := s.ToolSettings(op, installed)
	if err != nil || len(obj(d["tool_parameters"])) != 1 || jsonText(d["tool_configurations"]) != `{"days":{"type":"constant","value":3}}` || strings.Contains(jsonText(d), "canary") {
		t.Fatal(d, err)
	}
	tools = append(tools, provider.AuthoringTool{Provider: "weather", Kind: "mcp", Name: "forecast"})
	if _, err := s.ToolSettings(op, installed); err == nil {
		t.Fatal("ambiguous identity across provider kinds")
	}
}

func TestCanvasPackageDiscovery(t *testing.T) {
	s, _ := NewSession(Request{}, EditorOptions{}, Resolver{})
	dep := Dependency{Plugin: "pub/tools", Identifier: "pub/tools:1@a", Provider: "pub/tools/demo", Tools: []PackageTool{
		{Name: "lookup", Parameters: []Parameter{{Name: "q", Type: "string", Form: "llm"}, {Name: "key", Type: "secret-input", Form: "llm"}}},
	}}
	op := Operation{Kind: "install", ID: dep.Plugin}
	if _, _, err := s.Accept([]Operation{op}); err == nil {
		t.Fatal("accepted unseen package")
	}
	if result := jsonText(s.DiscoverPackages([]Dependency{dep})); strings.Contains(result, "secret-input") || !strings.Contains(result, "lookup") {
		t.Fatal(result)
	}
	plan, _, err := s.Accept([]Operation{op})
	if err != nil || len(plan.Dependencies) != 1 || len(plan.Operations) != 0 {
		t.Fatal(plan, err)
	}
	data, err := s.ToolSettings(Operation{Provider: dep.Provider, Tool: "lookup"}, func() []provider.AuthoringTool { t.Fatal("unnecessary lookup"); return nil })
	if err != nil || data["plugin_unique_identifier"] != dep.Identifier {
		t.Fatal(data, err)
	}
	if !ValidMarketQuery("文本 + tools/ask-1") || ValidMarketQuery("bad?x") || ValidMarketQuery(strings.Repeat("字", 65)) {
		t.Fatal("plugin name admission")
	}
}
