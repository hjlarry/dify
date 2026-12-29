package usecase_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

func TestInspectorOutputLifecycle(t *testing.T) {
	s := domain.OutputSnapshot{
		Run: "r", Graph: `{"nodes":[null,{},{"id":"a","data":{"type":"agent","version":"2","agent_node_kind":"dify_agent"}}]}`,
		Jobs:    map[string]string{"a": `{"declared_outputs":[{"name":"amount","type":"number"}]}`},
		Records: map[string]domain.OutputRecord{},
	}
	report := func() usecase.NodeOutputs {
		t.Helper()
		v, _, err := usecase.InspectOutputs(t.Context(), nil, s, "", "")
		if err != nil || len(v.Nodes) != 1 {
			t.Fatal(v, err)
		}
		return v.Nodes[0]
	}
	for state, want := range map[string]string{"": "pending", "running": "running", "paused": "failed", "exception": "failed", "failed": "failed", "succeeded": "ready"} {
		r := domain.OutputRecord{Status: state, Outputs: `{"text":"answer","amount":9007199254740993,"extra":false}`, Metadata: `{"attempt":2.0,"output_type_check":{"results":[null,{"name":"amount","status":"ready"}]},"output_check":{"results":[{"name":"amount","status":"not_produced"}]}}`}
		s.Records["a"] = r
		n := report()
		if len(n.Outputs) != 2 {
			t.Fatal(n)
		}
		amount := n.Outputs[1]
		if amount.Status != want || amount.Retried != 0 || amount.Type == nil || *amount.Type != "number" {
			t.Fatal(n)
		}
		if state == "succeeded" {
			if amount.Preview != json.Number("9007199254740993") || !amount.TypeCheck.Passed || !amount.OutputCheck.Passed {
				t.Fatal(amount)
			}
		} else if amount.Preview != nil || amount.TypeCheck != nil || amount.OutputCheck != nil {
			t.Fatal(amount)
		}
		_, full, err := usecase.InspectOutputs(t.Context(), nil, s, "a", "amount")
		if err != nil || full.Value != json.Number("9007199254740993") || full.Status != want {
			t.Fatal(full, err)
		}
	}
	s.Records["a"] = domain.OutputRecord{Status: "succeeded", Outputs: `{}`}
	if report().Outputs[0].Status != "not_produced" {
		t.Fatal(report())
	}
	for _, raw := range []string{"", "not json", "null", "[]", `{"amount":1} trailing`} {
		s.Records["a"] = domain.OutputRecord{Status: "succeeded", Outputs: raw}
		if field := report().Outputs[1]; field.Status != "ready" || field.Preview != nil {
			t.Fatal(field)
		}
	}
	s.Records["a"] = domain.OutputRecord{Status: "succeeded", Outputs: `{"extra":"value"}`}
	s.Jobs["a"] = "invalid"
	if got := report().Outputs; len(got) != 1 || got[0].Name != "extra" || got[0].Type != nil {
		t.Fatal(got)
	}
	s.Jobs["a"] = "{}"
	s.Graph = strings.Replace(s.Graph, `"agent_node_kind":"dify_agent"`, `"legacy":true`, 1)
	if got := report().Outputs; len(got) != 1 || got[0].Type != nil {
		t.Fatal(got)
	}
	s.Graph = "not json"
	if v, _, err := usecase.InspectOutputs(t.Context(), nil, s, "", ""); err != nil || v.Nodes == nil || len(v.Nodes) != 0 {
		t.Fatal(v, err)
	}
}
