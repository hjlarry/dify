package fragment

import (
	"testing"

	"github.com/google/uuid"
)

func TestCanvasVariableScopes(t *testing.T) {
	g := inspectDraft(t, false)
	g.nodes["i"].Data["type"] = "loop"
	g.aliases["model"] = "m"
	op := Operation{ID: "i", Kind: "add_variable"}
	add := func(cfg Object, want bool) string {
		t.Helper()
		op.Config = cfg
		key, err := g.addVariable(op)
		if (err == nil) != want {
			t.Fatalf("%v: %v", cfg, err)
		}
		return key
	}
	add(Object{"scope": "environment", "name": "key", "value_type": "string"}, false)
	add(Object{"scope": "environment", "name": "bad", "value_type": "boolean"}, false)
	add(Object{"scope": "environment", "name": "n", "value_type": "number", "value": false}, false)
	add(Object{"scope": "environment", "name": "n", "value_type": "number"}, true)
	if v := g.environment[1]; v.Value != 0 || uuid.Validate(v.ID) != nil {
		t.Fatal(v)
	}
	cfg := Object{"scope": "conversation", "name": "arr", "value_type": "array[object]", "value": []any{Object{"ok": true}}}
	add(cfg, false)
	g.chat = true
	add(cfg, true)
	obj(list(cfg["value"])[0])["ok"] = false
	if v := g.conversation[1]; obj(list(v.Value)[0])["ok"] != true {
		t.Fatal("initial value aliased")
	}
	add(Object{"scope": "loop", "name": "unsafe", "value_type": "object", "value": Object{"a": []any{Object{"constructor": 1}}}}, false)
	add(Object{"scope": "loop", "name": "x", "value_type": "string", "value_source": "variable", "value": arrayOf("model")}, false)
	cfg = Object{"scope": "loop", "name": "x", "value_type": "string", "value_source": "variable", "value": arrayOf("model", "text")}
	if add(cfg, true) != "i" {
		t.Fatal("did not mark loop")
	}
	add(cfg, false)
	if got := obj(list(g.nodes["i"].Data["loop_variables"])[0]); jsonText(got["value"]) != `["m","text"]` || got["var_type"] != "string" || got["value_type"] != "variable" {
		t.Fatal(got)
	}
}
func TestReplaceReadPreservesAssignment(t *testing.T) {
	g := inspectDraft(t, true)
	g.aliases["model"] = "m"
	n := sampleNode("a", "assigner", "")
	n.Data["items"] = []any{Object{"variable_selector": arrayOf("conversation", "x"), "input_type": "variable", "value": arrayOf("conversation", "x")}}
	old, next := []string{"conversation", "x"}, []string{"model", "text"}
	if err := g.replace(&n, old, next); err != nil {
		t.Fatal(err)
	}
	item := obj(list(n.Data["items"])[0])
	if jsonText(item["variable_selector"]) != `["conversation","x"]` || jsonText(item["value"]) != `["m","text"]` || next[0] != "model" {
		t.Fatal(item, next)
	}
	if err := g.replace(&n, old, next); err == nil {
		t.Fatal("write destination treated as read")
	}
	if err := g.replace(g.nodes["inner"], next, old); err != nil || g.nodes["inner"].Data["template"] != "{{#i.item#}} {{#conversation.x#}}" {
		t.Fatal(err)
	}
}
