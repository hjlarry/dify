package workflow

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func TestNodeVersionResolution(t *testing.T) {
	var manifest struct{ Registry map[string][]string }
	blob, err := os.ReadFile("parity/testdata/graphon/manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(blob, &manifest); err != nil || len(manifest.Registry) == 0 {
		t.Fatal(err)
	}
	for typ, versions := range manifest.Registry {
		for _, v := range versions {
			data := map[string]any{"type": typ, "version": v}
			if typ == "agent" && v == "2" {
				data["agent_node_kind"] = "dify_agent"
			}
			def, err := ResolveNode(data)
			if err != nil || def.Type != typ || def.Version != v {
				t.Errorf("%s %s: %v %v", typ, v, def, err)
			}
		}
	}
	for _, tc := range []struct{ typ, version, kind, wantType, wantV string }{
		{"agent", "2", "", "agent", "1"}, {"agent", "2", "dify_agent", "agent", "2"},
		{"agent-v2", "2", "dify_agent", "agent", "2"}, {"agent-v2", "2", "", "", ""},
		{"agent", "1", "", "agent", "1"}, {"agent", "2", "external_a2a", "agent", "2"},
		{"agent", "1", "external_a2a", "", ""}, {"agent", "2", "other", "", ""},
		{"assigner", "99", "", "assigner", "2"}, {"llm", "9", "", "llm", "1"},
		{"variable-assigner", "1", "", "variable-aggregator", "1"},
		{"human-input", "2", "", "", ""}, {"unsupported", "1", "", "", ""},
	} {
		data := map[string]any{"type": tc.typ, "version": tc.version}
		if tc.kind != "" {
			data["agent_node_kind"] = tc.kind
		}
		def, err := ResolveNode(data)
		if def.Type != tc.wantType || def.Version != tc.wantV || (tc.wantType == "") != (err != nil) || data["version"] != tc.version {
			t.Errorf("%v got %v, %v", tc, def, err)
		}
	}
	raw := []byte(`{"workflow":{"graph":{"nodes":[{"id":"root","data":{"type":"start"}},{"id":"old","data":{"type":"agent","version":"2"}},{"id":"new","data":{"type":"agent-v2","agent_node_kind":"dify_agent","version":"2","agent_output_routes":{"enabled":true}}}]}}}`)
	p, err := CompileDSL(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	old, _ := p.Node("old")
	native, _ := p.Node("new")
	if old.StoredVersion != "2" || old.Data()["version"] != "2" || old.Version != "1" || native.Execution != engine.Branch || native.Version != "2" {
		t.Fatal(old, native)
	}
}

func TestAdaptLegacyConfiguration(t *testing.T) {
	raw := []byte(`{"graph":{"nodes":[{"id":"s","data":{"type":"start"}},
    {"id":"tool","data":{"type":"tool","tool_configurations":{"app":{"app_id":"key"},"a":{"type":"variable","value":["s","x"]},"b":{"type":"constant","value":1}},"tool_parameters":{"b":{"type":"constant","value":2},"c":{"type":"variable","value":[]}}}},
    {"id":"form","data":{"type":"human-input","delivery_methods":[{"type":"email","config":{"recipients":{"whole_workspace":false,"items":[{"user_id":"u"}]}}}]}}]}}`)
	p, err := CompileDSL(raw, "")
	if err != nil {
		t.Fatal(err)
	}
	tool, _ := p.Node("tool")
	cfg := tool.Data()["tool_configurations"].(map[string]any)
	params := tool.Data()["tool_parameters"].(map[string]any)
	if cfg["a"] != "{{#s.x#}}" || cfg["b"] != json.Number("1") || cfg["app"] != nil || len(params) != 3 || params["b"].(map[string]any)["value"] != json.Number("2") || params["app"] == nil {
		t.Fatal(cfg, params)
	}
	form, _ := p.Node("form")
	recipients := form.Data()["delivery_methods"].([]any)[0].(map[string]any)["config"].(map[string]any)["recipients"].(map[string]any)
	if recipients["include_bound_group"] != false || recipients["items"].([]any)[0].(map[string]any)["reference_id"] != "u" {
		t.Fatal(recipients)
	}
}
