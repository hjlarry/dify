package domain

import "encoding/json"

func traceNodeMetadata(key string) bool {
	switch key {
	case "total_tokens", "total_price", "currency", "tool_info", "agent_log", "iteration_id", "iteration_index",
		"loop_id", "loop_index", "parallel_id", "parallel_start_node_id", "parent_parallel_id", "parent_parallel_start_node_id",
		"parallel_mode_run_id", "loop_duration_map", "error_strategy", "loop_variable_map", "datasource_info", "trigger_info", "completed_reason":
		return true
	}
	return false
}

func (n TraceNode) span(id string) TraceSpan {
	attrs := map[string]any{"node_id": n.Node, "node_execution_id": n.ID, "node_type": n.Type, "status": n.Status}
	for k, v := range n.Metadata {
		if traceNodeMetadata(k) {
			attrs[k] = v
		}
	}
	history, _ := n.Process["__dify_retry_history"].([]any)
	var attempts []any
	for _, item := range history {
		row, _ := item.(map[string]any)
		raw, _ := row["retry_index"].(json.Number)
		index, err := raw.Int64()
		if err != nil || index <= 0 {
			continue
		}
		attempts = append(attempts, map[string]any{"retry_index": index, "error": row["error"], "elapsed_time": row["elapsed_time"],
			"created_at": row["created_at"], "finished_at": row["finished_at"]})
	}
	if len(attempts) > 0 {
		attrs["retry_count"], attrs["retry_attempts"] = len(attempts), attempts
	}
	s := TraceSpan{ID: id, Name: n.Type, Kind: "chain", Status: traceStatus(n.Status, n.Failure), Start: n.Start, End: n.End,
		Inputs: n.Inputs, Outputs: n.Outputs, Attributes: attrs}
	if n.Title != "" {
		s.Name += "_" + n.Title
	}
	if n.Failure != "" {
		s.Error = &n.Failure
	}
	switch n.Type {
	case "tool", "agent":
		s.Kind = n.Type
	case "knowledge-retrieval":
		s.Kind = "retriever"
	case "llm":
		s.Kind = "llm"
		s.Inputs = n.Process["prompts"]
		if _, ok := n.Process["prompts"]; !ok {
			s.Inputs = []any{}
		}
		s.Model = traceValue(n.Process["model_name"])
		s.Provider = traceValue(n.Process["model_provider"])
		usage, _ := n.Process["usage"].(map[string]any)
		if len(usage) == 0 {
			usage, _ = n.Outputs["usage"].(map[string]any)
		}
		prompt, p := traceCount(usage["prompt_tokens"])
		completion, c := traceCount(usage["completion_tokens"])
		if p || c {
			total, ok := traceCount(usage["total_tokens"])
			if !ok {
				total = prompt + completion
			}
			s.Usage = &TraceUsage{Prompt: prompt, Completion: completion, Total: total}
		}
		s.FirstToken = traceFloat(usage["time_to_first_token"], false)
		amount := traceFloat(n.Metadata["total_price"], true)
		if currency, _ := n.Metadata["currency"].(string); amount != nil && currency != "" {
			s.Cost = &TraceCost{Amount: *amount, Currency: currency}
		}
	}
	return s
}
