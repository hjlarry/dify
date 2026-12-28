package usecase

import (
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"testing"
)

func TestPrivateDraftOutputProjection(t *testing.T) {
	n := domain.NodeRecord{ID: "id", Node: "start", Type: "start", Status: "succeeded"}
	secret, err := engine.Typed(engine.Secret, "private")
	if err != nil {
		t.Fatal(err)
	}
	run := func(result engine.Result, nested bool) []domain.DraftValue {
		t.Helper()
		values, err := DraftOutputs(n, result, nested)
		if err != nil {
			t.Fatal(err)
		}
		return values
	}
	init := engine.Result{Outputs: engine.Fields{"sys.user_id": "u", "sys.query": "q", "env.key": secret.Raw(), "conversation.x": 123}}
	values := run(init, false)
	if len(values) != 3 || values[0].Name != "query" || !values[0].Editable || values[1].Name != "user_id" || values[1].Editable || values[2].Visible || values[2].Name != "__dummy__" {
		t.Fatal(values)
	}
	n.Type = "llm"
	result := engine.Result{Outputs: engine.Fields{"finish_reason": "stop", "text": "output"}}
	if got := run(result, true); len(got) > 0 {
		t.Fatal(got)
	}
	if got := run(result, false); len(got) != 1 || got[0].Name != "text" {
		t.Fatal(got)
	}
	n.Type = "assigner"
	values = run(engine.Result{Writes: []engine.Write{{Selector: engine.Selector{"conversation", "x"}, Value: secret}}}, true)
	if len(values) != 2 || values[0].Node != "conversation" || values[0].Kind != "secret" || values[0].Execution != "" || values[1].Visible {
		t.Fatal("conversation projection")
	}
}
