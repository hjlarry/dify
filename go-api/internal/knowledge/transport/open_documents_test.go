package transport

import "testing"

func TestOpenBatchStatus(t *testing.T) {
	for _, tc := range []struct {
		want   string
		states []string
	}{
		{"indexing", nil}, {"available", []string{"disabled", "archived", "available"}}, {"queuing", []string{"queuing", "queuing"}}, {"paused", []string{"paused"}}, {"indexing", []string{"available", "paused"}}, {"error", []string{"indexing", "error", "available"}},
	} {
		var rows []object
		for _, v := range tc.states {
			rows = append(rows, object{"display_status": v})
		}
		result, _ := openBatchStatus(rows)
		if result != tc.want {
			t.Fatal(tc, result)
		}
	}
	_, first := openBatchStatus([]object{{"error": nil}, {"error": "first"}, {"error": "second"}})
	if first != "first" {
		t.Fatal(first)
	}
}
