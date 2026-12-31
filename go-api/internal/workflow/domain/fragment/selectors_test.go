package fragment

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCanvasSelectors(t *testing.T) {
	v := Object{"a": Object{"type": "variable", "value": arrayOf("a", "b")}, "b": Object{"plain": arrayOf("ignore", "me"), "value_selector": arrayOf("a", "o", "x")}, "c": "{{#x.字段#}} {{#sys.query#}} {{#ignore#}}", "d": Object{"variables": []any{arrayOf("x", "o")}}}
	if got := jsonText(paths(v)); got != `[["a","b"],["a","o","x"],["x","字段"],["sys","query"],["x","o"]]` {
		t.Fatal(got)
	}
	m := selectors(v, "", func(path []string) []string {
		if path[0] == "x" {
			path[0] = "n"
		}
		return path
	}).(Object)
	if m["c"] != "{{#n.字段#}} {{#sys.query#}} {{#ignore#}}" || m["c"] == v["c"] || jsonText(obj(m["b"])["plain"]) != `["ignore","me"]` {
		t.Fatal(m)
	}
	d := Object{"model": Object{"provider": "v", "name": "x"}, "outputs": Object{"old": true}}
	patch := Object{"model": Object{"name": "new"}, "outputs": Object{"key": true}}
	merge(d, patch)
	obj(patch["outputs"])["key"] = false
	if jsonText(d) != `{"model":{"name":"new","provider":"v"},"outputs":{"key":true}}` {
		t.Fatal(d)
	}
}

// spec: workflow-point-and-talk/inspect-redacted-node-configuration-before-editing
// spec: workflow-point-and-talk/keep-platform-managed-secrets-outside-model-context
func TestCanvasConfigRedaction(t *testing.T) {
	d := Object{"type": "tool", "title": "public", "headers": "HIDDEN", "authorization": "HIDDEN", "cookies": "HIDDEN", "credential_id": "HIDDEN", "token": "HIDDEN", "plugin_unique_identifier": "HIDDEN", "paramSchemas": []any{Object{"type": "secret-input", "name": "pin"}}, "parameters_schema": []any{Object{"type": "secret-input", "name": "bearer"}}, "parameters": Object{"pin": "HIDDEN", "bearer": "HIDDEN", "ok": "visible"}, "model": Object{"name": "n", "credentials": "HIDDEN", "completion_params": Object{"password": "HIDDEN", "max_tokens": 9}}}
	if got := jsonText(sanitizedConfig(d)); got != `{"model":{"completion_params":{"max_tokens":9},"name":"n"},"parameters":{"ok":"visible"},"title":"public"}` {
		t.Fatal(got)
	}
	d["desc"] = strings.Repeat("界", 4097)
	d["examples"] = make([]any, 76)
	if got := sanitizedConfig(d); utf8.RuneCountInString(text(got["desc"])) != 4001 || len(list(got["examples"])) != 64 {
		t.Fatal("limits")
	}
	d["extra"] = d["desc"]
	if got := sanitizedConfig(d); got["_truncated"] != true || got["desc"] != nil || got["title"] != "public" || strings.Contains(jsonText(got), "HIDDEN") {
		t.Fatal("truncated")
	}
	if obj(d["parameters"])["pin"] != "HIDDEN" {
		t.Fatal("mutated original")
	}
}

func TestDraftReferenceOrder(t *testing.T) {
	var n Node
	if err := decode([]byte(`{"id":"loop","data":{"type":"loop","loop_variables":[{"z":"{{#v.a#}}","a":"{{#v.b#}}"}],"break_conditions":[{"variable_selector":["inner","text"]}]}}`), &n); err != nil {
		t.Fatal(err)
	}
	if got := jsonText(n.references()); got != `[["v","a"],["v","b"],["inner","text"]]` {
		t.Fatal(got)
	}
}

// spec: workflow-point-and-talk/inspect-redacted-node-configuration-before-editing
// spec: workflow-point-and-talk/keep-platform-managed-secrets-outside-model-context
func TestCanvasEditKeepsPrivateSettings(t *testing.T) {
	n := sampleNode("http", "http-request", "")
	n.Data["authorization"] = Object{"type": "api-key", "config": Object{"api_key": "private-value"}}
	n.Data["headers"] = "Cookie: private-value"
	n.Data["url"] = "https://service.example/old"
	e, err := NewEditor(Draft{Nodes: []Node{n}}, EditorOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Apply([]Operation{{Kind: "update", NodeType: "http-request", ID: "http", Config: Object{"url": "https://service.example/new"}}}); err != nil {
		t.Fatal(err)
	}
	actual := e.nodes["http"].Data
	if actual["headers"] != n.Data["headers"] || jsonText(actual["authorization"]) != jsonText(n.Data["authorization"]) || actual["url"] == n.Data["url"] {
		t.Fatal("private request settings lost or unrelated update ignored")
	}
	visible := jsonText(e.Inspect("http", true))
	if strings.Contains(visible, "private-value") || strings.Contains(jsonText(e.Issues()), "private-value") || !strings.Contains(visible, "service.example/new") {
		t.Fatal("incorrect visibility after edit")
	}
}
