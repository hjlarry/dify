package domain

import (
	"encoding/json"
	"testing"
	"time"
)

func TestTraceHierarchy(t *testing.T) {
	now := time.Unix(1000, 0)
	frame := func(index any) map[string]any {
		return map[string]any{"iteration_id": "iter", "iteration_index": index}
	}
	nodes := []TraceNode{
		{ID: "a", Node: "one", Predecessor: "two"},
		{ID: "b", Node: "two", Predecessor: "one"},
		{ID: "c", Node: "three", Predecessor: "two"},
		{ID: "container", Node: "iter"},
		{ID: "d", Node: "inside", Metadata: frame(json.Number("0")), Start: now, End: now.Add(time.Second)},
		{ID: "e", Node: "inside", Metadata: frame("a:1"), Start: now, End: now.Add(time.Second)},
		{ID: "f", Node: "next", Metadata: frame(json.Number("0")), Predecessor: "inside", Start: now.Add(time.Second), End: now.Add(2 * time.Second), Status: "failed"},
		{ID: "outside", Node: "end", Predecessor: "inside"},
		{ID: "invalid", Node: "bad", Metadata: frame(-1)},
		{ID: "t", Node: "one", ToolParent: "c", Process: map[string]any{"workflow_tool_invocation_id": "run"}},
		{ID: "t2", Node: "two", Predecessor: "one", ToolParent: "c", Process: map[string]any{"workflow_tool_invocation_id": "run"}},
	}
	parents, groups := traceHierarchy(nodes)
	if len(parents) != 7 || parents["c"] != "b" || parents["t"] != "c" || parents["t2"] != "t" || parents["invalid"] != "container" {
		t.Fatal(parents)
	}
	if parents["d"] != "iteration:container:0" || parents["f"] != parents["d"] || parents["e"] != "iteration:container:a:1" {
		t.Fatal(parents)
	}
	if len(groups) != 2 || !groups[0].Failed || groups[1].Failed || groups[0].Start != now || groups[0].End != now.Add(2*time.Second) {
		t.Fatal(groups)
	}
}
