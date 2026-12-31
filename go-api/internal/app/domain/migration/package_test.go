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

func TestImportReferences(t *testing.T) {
	var refs References
	graph := Resource{"nodes": []any{
		Resource{"id": "docs", "data": Resource{"type": "tool", "provider_type": "mcp", "provider_id": "reader", "tool_name": "fetch"}},
		Resource{"id": "ag", "data": Resource{"type": "agent", "tools": []any{
			Resource{"provider_type": "api", "provider_name": "lookup", "provider_id": "old"},
			Resource{"provider_type": "mcp", "provider_name": "Reader", "tool": "list"},
			Resource{"type": "mcp", "provider_name": "Reader", "tool": "fetch"},
		}}},
	}}
	refs.Scan(Resource{"name": "QA"}, Resource{"workflow": Resource{"graph": graph}})
	refs.Scan(Resource{"id": "fallback"}, Resource{"graph": graph})
	if !slices.Equal(refs.API["lookup"], []string{"old", "old"}) {
		t.Fatal(refs)
	}
	want := "missing in target tenant; referenced by QA / fetch; QA / list; fallback / fetch; fallback / list; configure it manually before running the workflow."
	if got := refs.MissingMCP("reader", "Reader"); got != want {
		t.Fatal(got)
	}
	var result ImportResult
	result.Map(WorkflowTool, "tool", "target", "wf")
	result.Map(API, "lookup", "v1", refs.API["lookup"]...)
	result.Map(API, "lookup", "v2", "old", "other", "")
	if got := result.Mappings(); len(got) != 3 || got[0].Source != "old" || got[0].Target != "v2" || got[2].Kind != WorkflowTool || result.IDs["old"] != "v2" {
		t.Fatal(got)
	}
	for strategy, want := range map[string]string{"skip": "skipped", "update": "updated", "fail": ""} {
		opts := Options{Conflict: strategy}
		if got, err := opts.Action(API, "lookup", "id"); got != want || (err != nil) != (want == "") {
			t.Fatal(got, err)
		}
		if got, err := opts.Action(API, "lookup", ""); got != "created" || err != nil {
			t.Fatal(got, err)
		}
	}
}
