package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// Generated with 1.21.1 services.workflow.graph_diff.draft_token.
func TestDraftHash(t *testing.T) {
	check := func(w WorkflowDocument, want string) {
		t.Helper()
		got, err := w.DraftHash()
		if err != nil || got != want {
			t.Fatalf("draft hash %s, want %s (%v)", got, want, err)
		}
	}
	check(WorkflowDocument{}, "e637d3157f0580b5880ac3412b204fcebd33ff8cbad40b8628be29b06b5b0bce")
	const expected = "1c9f636dc66abe3acd5aa5748c31fa74179590c55a18d4e0f61b8696ef958b97"
	w := WorkflowDocument{Features: map[string]any{"test": "你好"}, Environment: Variables{
		{ID: "s", Name: "hidden", Type: "secret", Value: "ciphertext"},
		{ID: "n", Name: "value", Type: "number", Value: json.Number("1.5")},
		{ID: "m", Name: "model", Type: "llm", Value: map[string]any{"provider": "a", "name": "b", "mode": "chat"}},
	}, Conversation: Variables{{ID: "c", Name: "score", Type: "integer", Value: json.Number("4")}}}
	check(w, expected)
	w.Environment[0].Value = "rotated"
	check(w, expected)
	w.Conversation[0].Value = json.Number("5")
	if got, err := w.DraftHash(); err != nil || got == expected {
		t.Fatal("conversation value was ignored", err)
	}
	w.Conversation[0].Value = json.Number("4")
	w.Features["test"] = false
	if got, err := w.DraftHash(); err != nil || got == expected {
		t.Fatal("features were ignored", err)
	}
}

func TestDraftHashEditorDefaults(t *testing.T) {
	raw := `{"nodes":[
		{"id":"node","position":{"x":8},"data":{"selected":true,"type":"start","variables":[{"variable":"x","label":"input","type":"text-input"}]}},
		{"id":"gate","data":{"type":"if-else","conditions":[],"_connectedSourceHandleIds":["true"]}},
		{"id":"reply","data":{"type":"end","outputs":[{"variable":"reply","value_selector":["node","x"]}],"_connectedTargetHandleIds":["target"]}}],
		"edges":[{"source":"gate","target":"reply","sourceHandle":"true"},{"source":"node","target":"gate"},{"source":"node","target":"gate","sourceHandle":"source"}]}`
	var w WorkflowDocument
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&w.Graph); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(w.Graph)
	want := "d770de32d62de7de8fac21f1ceccf10eb650b8624eeb900958f350ab77f72a6a"
	if got, err := w.DraftHash(); err != nil || got != want {
		t.Fatal(got, err)
	}
	after, _ := json.Marshal(w.Graph)
	if string(before) != string(after) {
		t.Fatal("comparison modified stored graph")
	}
	for _, item := range w.Graph["nodes"].([]any) {
		node := obj(item)
		node["data"] = editorData(obj(node["data"]))
	}
	if got, err := w.DraftHash(); err != nil || got != want {
		t.Fatal("explicit defaults changed draft hash", got, err)
	}
}

func TestEditorFilterAliases(t *testing.T) {
	in := map[string]any{"type": "knowledge-retrieval-v2", "metadata_filters": map[string]any{"node_kinds": []any{"section"}}}
	got := obj(editorData(in)["metadata_filters"])
	if !reflect.DeepEqual(got["nodeKinds"], []any{"section"}) || got["node_kinds"] == nil || obj(in["metadata_filters"])["nodeKinds"] != nil {
		t.Fatal(got)
	}
}
