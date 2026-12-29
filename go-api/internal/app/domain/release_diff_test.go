package domain

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestReleaseDiff(t *testing.T) {
	doc := func(raw string) WorkflowDocument {
		t.Helper()
		var d WorkflowDocument
		dec := json.NewDecoder(strings.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	released := doc(`{"graph":{"nodes":[{"id":"b","data":{"type":"end"}},{"id":"a","data":{"type":"start","x":1,"title":"A"}}],
 "edges":[{"source":"a","target":"b"}]},"features":{"a":1}}`)
	edited := doc(`{"graph":{"nodes":[{"id":"a","position":{"x":52},"data":{"type":"start","x":1.0,"title":"A","selected":true,"variables":[]}},
 {"id":"b","data":{"type":"end","outputs":[],"_connectedTargetHandleIds":["target"]}}],
 "edges":[{"id":"1","source":"a","sourceHandle":"source","target":"b"},{"id":"2","source":"a","target":"b"}]},"features":{"a":1.0}}`)
	if !edited.SameGraph(released.Graph) {
		t.Fatal("layout and editor defaults invalidated the run")
	}
	before := edited.ChangesSince(&released)
	encoded, err := json.Marshal(before)
	if err != nil || strings.Contains(string(encoded), "null") || len(before.NodesChanged) > 0 || len(before.EdgesAdded) > 0 || len(before.EdgesRemoved) > 0 || before.FeaturesChanged {
		t.Fatal(before, err)
	}
	released.Environment = Variables{{Name: "OLD", Type: "secret", Value: "not-for-output"}, {Name: "STABLE", Type: "secret", Value: "not-for-output"}}
	newer := doc(`{"graph":{"nodes":[{"id":"z","data":{"type":"end","title":"Z"}},
 {"id":"a","data":{"type":"start","x":2,"new":null,"title":"renamed"}},{"id":"c","data":{"type":"code","code":"not-for-output"}}],
 "edges":[{"source":"a","target":"c","sourceHandle":"yes"}]},"features":{"a":2}}`)
	newer.Environment = Variables{{Name: "STABLE", Type: "secret", Value: "not-for-output-2"}, {Name: "NEW"}}
	d := newer.ChangesSince(&released)
	if !d.Published || !d.FeaturesChanged || newer.SameGraph(released.Graph) ||
		!reflect.DeepEqual(d.NodesAdded, []NodeChange{{"c", "code", "", []string{}}, {"z", "end", "Z", []string{}}}) ||
		!reflect.DeepEqual(d.NodesRemoved, []NodeChange{{"b", "end", "", []string{}}}) ||
		!reflect.DeepEqual(d.NodesChanged, []NodeChange{{"a", "start", "renamed", []string{"title", "x"}}}) ||
		!reflect.DeepEqual(d.EdgesAdded, []string{"a → c (yes)"}) || !reflect.DeepEqual(d.EdgesRemoved, []string{"a → b (source)"}) ||
		!reflect.DeepEqual(d.EnvAdded, []string{"NEW"}) || !reflect.DeepEqual(d.EnvRemoved, []string{"OLD"}) {
		t.Fatal(d)
	}
	if text, err := json.Marshal(d); err != nil || strings.Contains(string(text), "not-for-output") {
		t.Fatal("raw configuration disclosed")
	}
	first := newer.ChangesSince(nil)
	if first.Published || first.FeaturesChanged || len(first.NodesAdded) != 3 || len(first.EnvAdded) != 2 {
		t.Fatal(first)
	}
	if graphEqual(json.Number("9007199254740993"), json.Number("9007199254740992.0")) || !graphEqual(json.Number("1.0e2"), json.Number("100")) {
		t.Fatal("rounded integer comparison")
	}
}
