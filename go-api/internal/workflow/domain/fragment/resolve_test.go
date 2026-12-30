package fragment

import (
	"strings"
	"testing"
)

func TestResolveEdits(t *testing.T) {
	r := Resolver{Models: map[Model]bool{{"demo", "chat"}: true}, ExistingType: func(string) string { return "llm" }}
	group, err := Operations("apply_edits", `{"operations":[
 {"kind":"input","id":"s","inputs":[{"name":"query"}]},
 {"kind":"update","id":"m","config":{"type":"llm","title":"Test","structured_output_enabled":true,"model":{"provider":"demo","name":"chat"}}},
 {"kind":"add_variable","id":"env","config":{"scope":"environment","name":"n","value_type":"boolean"}}
 ]}`)
	if err != nil {
		t.Fatal(err)
	}
	before := jsonText(group)
	invalid, err := r.Resolve(group, 2)
	if err == nil || !strings.HasPrefix(err.Error(), "Operation 5: environment") || len(invalid.Operations) != 0 || jsonText(group) != before {
		t.Fatal(invalid, err)
	}
	p, err := r.Resolve(group[:2], 2)
	if err != nil || p.Operations[0].Fields[0].Name != "query" || len(p.Operations[0].Inputs) != 0 {
		t.Fatal(p, err)
	}
	m := p.Operations[1]
	if m.Title != "Test" || m.Config["type"] != nil || m.Config["structured_output_switch_on"] != true || obj(m.Config["model"])["mode"] != "chat" || jsonText(group) != before {
		t.Fatal(m)
	}
	delete(r.Models, Model{"demo", "chat"})
	if _, err := r.Resolve(group[:2], 0); err == nil || !strings.Contains(err.Error(), "list_models") {
		t.Fatal(err)
	}
	for _, field := range []string{"id", "start_node_id", "credential_id", "parentId", "plugin_unique_identifier", "fake secret"} {
		op := newOperation("update", "m")
		op.Config[field] = "secret value"
		if _, err := r.Resolve([]Operation{op}, 0); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(field, err)
		}
	}
}

func TestDependencyResolution(t *testing.T) {
	r := Resolver{Packages: []Dependency{{Plugin: "p", Identifier: "p:1", Provider: "p/tool", Tools: []PackageTool{{Name: "find", Output: Object{"secret": true}}}}}}
	install, tool := newOperation("install", "p"), newOperation("tool", "t")
	tool.Provider, tool.Tool = "p/tool", "find"
	p, err := r.Resolve([]Operation{install, tool}, 0)
	if err != nil || len(p.Operations) != 1 || len(p.Dependencies) != 1 || strings.Contains(jsonText(p), "secret") {
		t.Fatal(p, err)
	}
	tool.Tool = "other"
	if _, err := r.Resolve([]Operation{tool}, 0); err == nil {
		t.Fatal("unverified marketplace tool")
	}
	if _, err := r.Resolve([]Operation{install}, 64); err == nil {
		t.Fatal("operation limit")
	}
}
