package migration

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestV1Envelope(t *testing.T) {
	p := NewPackage(Template(), Workspace{ID: "src", Name: "示例"}, time.Unix(1, 999))
	raw, err := json.Marshal(p)
	if err != nil || !strings.Contains(string(raw), `"target_tenant":null,"created_at":"1970-01-01T00:00:01Z"`) {
		t.Fatal(string(raw), err)
	}
	got, err := ReadPackage(strings.NewReader(string(raw)))
	if err != nil || !reflect.DeepEqual(got, p) {
		t.Fatal(got, err)
	}
	minimal, err := ReadPackage(strings.NewReader(`{"metadata":{"version":1}}`))
	if err != nil || minimal.Metadata.Import != Template().Import {
		t.Fatal(minimal, err)
	}
	for _, bad := range []string{`{}`, `{"metadata":{"version":2}}`, `{"metadata":{"version":"1","source_scope":"all"}}`, `{"metadata":{"version":"1","target_tenant":{"mode":"user"}}}`,
		`{"metadata":{"version":1},"tools":[null]}`, `{"metadata":{"version":"1"},"workflow_tools":"bad"}`, `{"metadata":{"version":"1"}}{}`} {
		if _, err := ReadPackage(strings.NewReader(bad)); err == nil {
			t.Error("invalid package accepted", bad)
		}
	}
}

func TestMigrationDependencies(t *testing.T) {
	var doc Resource
	err := json.Unmarshal([]byte(`{"graph":{"nodes":[null,{"data":{"type":"tool","provider_type":"CUSTOM","provider_name":"city","provider_id":"api"}}]},"workflow":{"graph":{"nodes":[
 {"data":{"type":"tool","provider_type":"api","provider_id":"api"}},
 {"data":{"type":"agent","tools":"bad","agent_parameters":{"tools":{"value":[false,{"provider_type":"workflow","provider_id":"work"},{"type":"mcp","provider":"search"}]}}}},
 {"data":{"type":"agent","tools":[],"agent_parameters":{"tools":{"value":[{"provider_id":"ignored"}]}}}},
 {"data":{"type":"agent","tools":[{"provider_name":"builtin"},{"provider_id":"api","provider_type":"mcp"}]}},
 {"data":{"type":"other","provider_id":"work"}}
 ]}}}`), &doc)
	if err != nil {
		t.Fatal(err)
	}
	deps := Discover(doc)
	expected := []Dependency{{API, "api", "city", "tool_node"}, {WorkflowTool, "work", "", "agent_node"}, {MCP, "search", "", "agent_node"}, {Plugin, "builtin", "builtin", "agent_node"}, {MCP, "api", "", "agent_node"}}
	if !slices.Equal(deps, expected) {
		t.Fatal(deps)
	}
	if v := ProviderIDs([]string{"extra", "extra", ""}, deps, API); !slices.Equal(v, []string{"extra", "city"}) {
		t.Fatal(v)
	}
	Rewrite(doc, map[string]string{"api": "new-api", "work": "new-work", "ignored": "override", "search": "not_an_id"})
	out, _ := json.Marshal(doc)
	if strings.Count(string(out), `"new-api"`) != 3 || strings.Count(string(out), `"new-work"`) != 2 || strings.Contains(string(out), "override") || strings.Contains(string(out), "not_an_id") {
		t.Fatal(string(out))
	}
}
