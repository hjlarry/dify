package generation

import (
	"fmt"
	"slices"
	"testing"
)

func TestPlannedToolIdentity(t *testing.T) {
	tools := []Tool{{Kind: "builtin", Provider: "a", Name: "get"}, {Kind: "mcp", Provider: "a", Name: "get"}, {Kind: "api", Provider: "test", Name: "read"}}
	selector := Object{"provider_name": " a ", "tool_name": " get "}
	n := Object{"node_type": "tool", "id": "n", "tool": selector, "purpose": "test/read"}
	p := Plan{Nodes: []Object{n}}
	for _, typ := range []any{"api", "", nil, false} {
		selector["provider_type"] = typ
		if e := p.ToolIssues(tools); len(e) != 1 || e[0].Code != "UNKNOWN_TOOL" || *e[0].NodeID != "n" {
			t.Fatal(typ, e)
		}
	}
	delete(selector, "provider_type")
	if v, bad := PlannedTool(n, tools); !bad || v != nil {
		t.Fatal("ambiguous legacy pair resolved")
	}
	selector["provider_type"] = " mcp "
	if v, bad := PlannedTool(n, tools); bad || v != &tools[1] {
		t.Fatal(v, bad)
	}
	delete(n, "tool")
	for phrase, expected := range map[string]*Tool{"mcp:a/get.": &tools[1], "a/get": nil, "a/get and test/read": nil, "from(test/read)": &tools[2], "test/read.exe": nil, "test/read-1": nil, "other/test/read": nil, "xtest/read": nil, "test/read:more": nil} {
		n["purpose"] = phrase
		if got, bad := PlannedTool(n, tools); bad || got != expected {
			t.Fatal(phrase, got)
		}
	}
}

func TestToolRouting(t *testing.T) {
	tools := make([]Tool, 100)
	for i := range tools {
		tools[i] = Tool{Provider: "db", Kind: "api", Name: fmt.Sprintf("readRow%d", i)}
	}
	tools[63].Label = "查询历史"
	r := Request{Instruction: "please use DB/READROW91.", Current: &Graph{Nodes: []Object{{"data": Object{"type": "tool", "provider_id": "db", "tool_name": "readRow90", "provider_type": "api"}}}}}
	if list := r.PromptTools(tools[:24], nil); len(list) != 24 {
		t.Fatal(list)
	}
	for _, answer := range []Object{nil, {"needs_tools": true, "queries": []any{}}, {"needs_tools": true, "queries": []any{Object{"capability": "no-match"}}}} {
		got := r.PromptTools(tools, answer)
		if len(got) != 80 || got[0].Name != "readRow90" || got[1].Name != "readRow91" || got[2].Name != "readRow0" {
			t.Fatal("lost a pinned tool during fallback")
		}
	}
	got := r.PromptTools(tools, Object{"needs_tools": false, "queries": []any{}})
	if len(got) != 2 {
		t.Fatal("pinned tools required")
	}
	got = r.PromptTools(tools, Object{"needs_tools": true, "queries": []any{Object{"capability": "read row"}, Object{"capability": "readRow99"}}})
	if len(got) != 6 {
		t.Fatal("per-provider limit must not include pinned tools", got)
	}
	got = r.PromptTools(tools, Object{"needs_tools": true, "queries": []any{Object{"capability": "查询历史"}}})
	if !slices.ContainsFunc(got, func(v Tool) bool { return v.Label == "查询历史" }) {
		t.Fatal(got)
	}
}
