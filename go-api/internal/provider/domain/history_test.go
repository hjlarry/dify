package domain

import (
	"context"
	"testing"
)

type promptTokens int

func (c promptTokens) LLMTokens(context.Context, Model, []Object, []Object) (int, error) {
	return int(c), nil
}

func TestOutputReservation(t *testing.T) {
	schema := Object{"model_properties": Object{"context_size": 120}, "parameter_rules": []any{Object{"name": "max_output", "use_template": "max_tokens"}}}
	for _, pair := range [][2]int{{10, 40}, {80, 40}, {90, 30}, {117, 16}, {139, 16}} {
		req := LLMRequest{Parameters: Object{"max_output": 40}}
		counter := promptTokens(pair[0])
		budget, err := HistoryBudget(t.Context(), counter, req, schema)
		if err != nil || budget != max(0, 80-pair[0]) {
			t.Fatal(pair, budget, err)
		}
		if err := FitOutput(t.Context(), counter, &req, schema); err != nil || req.Parameters["max_output"] != pair[1] {
			t.Fatal(pair, req.Parameters, err)
		}
	}
}
