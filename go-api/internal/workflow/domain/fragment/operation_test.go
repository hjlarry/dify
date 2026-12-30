package fragment

import (
	"strings"
	"testing"
)

func TestEditCommands(t *testing.T) {
	ops, err := Operations("apply_edits", `{"operations":[{"kind":"llm","id":"m","dx":1.0,"inputs":[{"name":"q","source":"s"}]},{"kind":"link","id":"s","target":"m"}]}`)
	if err != nil || len(ops) != 2 || ops[0].DX != 1 || ops[0].Inputs[0].Output != "text" || ops[1].Handle != "source" || ops[1].Fields == nil || ops[1].Config == nil {
		t.Fatal(ops, err)
	}
	for _, c := range []struct{ tool, raw, want string }{
		{"move_to_container", `{"id":"m","parent":"p"}`, "m"},
		{"replace_variable_reference", `{"id":"e","old":["s","a"],"new":["m","text"]}`, "e"},
		{"add_variable", `{"name":"x","value_type":"string","scope":"conversation"}`, "conversation"},
		{"add_variable", `{"name":"x","value_type":"number","scope":"environment"}`, "env"},
		{"add_variable", `{"name":"x","value_type":"boolean","scope":"loop","id":"p"}`, "p"},
	} {
		ops, err := Operations(c.tool, c.raw)
		if err != nil || len(ops) != 1 || ops[0].ID != c.want || ops[0].Kind != c.tool {
			t.Fatal(ops, err)
		}
		if c.tool == "add_variable" && (ops[0].Config["value_source"] != "constant" || ops[0].Config["description"] != "") {
			t.Fatal(ops)
		}
	}
	for _, raw := range []string{
		`{"kind":"llm","id":"n","private":"token"}`, `{"kind":"unknown","id":"n"}`,
		`{"kind":"link","id":"","target":"n"}`, `{"kind":"update","id":"n","inputs":[{}]}`, `{"kind":"move","id":"n","dy":5001}`, `{"kind":"delete","id":"n"}trailer`,
	} {
		ops, err := Operations("emit_operation", raw)
		if ops != nil || err == nil || strings.Contains(err.Error(), "private") || strings.Contains(err.Error(), "token") {
			t.Fatal(ops, err)
		}
	}
}
