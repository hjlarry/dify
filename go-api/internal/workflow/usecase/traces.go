package usecase

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/langgenius/dify/go-api/internal/workflow/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
)

func processFields(raw any, child bool) engine.Fields {
	process, _ := raw.(engine.Fields)
	process = maps.Clone(process)
	delete(process, "__dify_retry_history")
	if child {
		delete(process, "workflow_tool_invocation_id")
		delete(process, "workflow_tool_root_app_id")
	}
	return process
}

func retryIndex(a engine.Fields) int64 {
	if len(a) != 9 {
		return 0
	}
	index, _ := a["retry_index"].(json.Number)
	value, err := index.Int64()
	if err != nil || value < 1 {
		return 0
	}
	if _, ok := a["error"].(string); !ok {
		return 0
	}
	for _, key := range []string{"inputs", "outputs", "process_data", "execution_metadata"} {
		if _, ok := a[key].(engine.Fields); !ok {
			return 0
		}
	}
	for _, key := range []string{"created_at", "finished_at"} {
		t, _ := a[key].(json.Number)
		if _, err := t.Int64(); err != nil {
			return 0
		}
	}
	elapsed, _ := a["elapsed_time"].(json.Number)
	if v, err := elapsed.Float64(); err != nil || v < 0 {
		return 0
	}
	return value
}

// NodeDetails accepts both the Python process_data retry envelope and the
// individual attempt rows written by the Go dispatcher. Correlation fields
// needed for joins must not appear in a child trace's public process_data.
func NodeDetails(rows []domain.NodeTrace, child bool) []engine.Fields {
	out := make([]engine.Fields, 0, len(rows))
	retries := map[string]int{}
	for _, row := range rows {
		item := maps.Clone(row.Data)
		if child {
			item["node_execution_id"] = row.Execution
		}
		process, _ := item["process_data"].(engine.Fields)
		history, _ := process["__dify_retry_history"].([]any)
		item["process_data"] = processFields(process, child)
		if item["status"] == "retry" {
			retries[row.Execution]++
			item["retry_index"] = retries[row.Execution]
		}
		attempts := map[int64]engine.Fields{}
		for _, raw := range history {
			attempt, _ := raw.(engine.Fields)
			index := retryIndex(attempt)
			if index > 0 && attempts[index] == nil {
				attempts[index] = attempt
			}
		}
		for _, idx := range slices.Sorted(maps.Keys(attempts)) {
			retry := maps.Clone(item)
			a := attempts[idx]
			meta := engine.Fields{}
			base, _ := item["execution_metadata"].(engine.Fields)
			maps.Copy(meta, base)
			maps.Copy(meta, a["execution_metadata"].(engine.Fields))
			maps.Copy(retry, a)
			retry["process_data"] = processFields(a["process_data"], child)
			retry["execution_metadata"] = meta
			retry["inputs_truncated"], retry["outputs_truncated"], retry["process_data_truncated"] = false, false, false
			retry["id"], retry["status"] = fmt.Sprintf("%s:retry:%d", item["id"], idx), "retry"
			out = append(out, retry)
		}
		out = append(out, item)
	}
	return out
}
