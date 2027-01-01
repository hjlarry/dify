package domain

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExternalTraceIdentity(t *testing.T) {
	if got := stepKey([]string{"第一步"}, "trace-1", "a,b"); got != "dc95ad4f4f8515bbb42acd85b60bf419d04b0554bf32cfb03968f3cfa24d6a00" {
		t.Fatal(got)
	}
	var c ExternalCarrier
	dec := json.NewDecoder(strings.NewReader(`{"trace_id":"trace","steps":[
  {"step_id":"a","parent_step_id":"b","total_tokens":true,"parameters":{"credentials":"private","BASE64":"private","url":"https://example.org?api-key=private"}},
  {"step_id":"b","parent_step_id":"a","total_tokens":1.5},
  {"step_id":"c","total_tokens":"00013","step_action":{"agent_invocation":{"response_trace":{"trace_id":"nested","steps":[{"step_id":"a"}]}}}},
  {"step_id":"d","trace_id":"wrong"}, {}, null]}`))
	dec.UseNumber()
	if err := dec.Decode(&c.Payload); err != nil {
		t.Fatal(err)
	}
	trace := c.Normalize()
	if len(trace.Steps) != 4 || len(trace.Issues) != 2 {
		t.Fatal(trace)
	}
	ResolveExternalParents(trace.Steps)
	for _, step := range trace.Steps {
		if step.ParentKey != nil || step.ID != "c" && step.Tokens != nil {
			t.Fatal(step)
		}
		raw, _ := json.Marshal(step.Raw)
		if strings.Contains(string(raw), "private") {
			t.Fatal("trace credential leak")
		}
	}
	if trace.Steps[2].Tokens == nil || *trace.Steps[2].Tokens != 13 || trace.Steps[3].Key == trace.Steps[0].Key || trace.Steps[3].Path[0] != "c" {
		t.Fatal(trace.Steps)
	}
	changed := trace.Steps[0]
	changed.Hash = "changed"
	other := "new-parent"
	changed.Parent = &other
	if _, ok := trace.Steps[0].Enrich(changed); ok {
		t.Fatal("overwrote existing parent")
	}
}
